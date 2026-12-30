package model

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

const subscriptionGroupOrderOption = "payment_setting.subscription_group_order"

// The subscription group order lists groups from the lowest to the highest.
// It is checked when it is saved: a list of distinct group names, or nothing.
func TestSubscriptionGroupOrderOptionIsValidated(t *testing.T) {
	for _, value := range []string{`["low","mid","high"]`, `[]`} {
		assert.NoError(t, validateOptionValue(subscriptionGroupOrderOption, value), value)
	}
	for _, value := range []string{`"low,mid,high"`, `{"low":1}`, `["low",2]`, `["low",""]`, `["low"," mid"]`, `["low","mid","low"]`, `null`, ``} {
		assert.Error(t, validateOptionValue(subscriptionGroupOrderOption, value), value)
	}
}

// With a subscription group order, a plan never moves a user to a lower group
// and a subscription's end takes away only a group that subscription gave.
// Without one, and for a group the order does not name, a subscription moves
// and returns a user's group as it always did.
func TestSubscriptionGroupOrderDatabaseMatrix(t *testing.T) {
	const noOrder, ordered = `[]`, `["low","mid","high"]`
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(filepath.Join(t.TempDir(), "group-order.db"))
			case "mysql":
				dsn := os.Getenv("TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("TEST_MYSQL_DSN is not configured")
				}
				driver = mysql.Open(dsn)
			case "postgres":
				dsn := os.Getenv("TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("TEST_POSTGRES_DSN is not configured")
				}
				driver = postgres.Open(dsn)
			}
			db, err := gorm.Open(driver, &gorm.Config{})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			previousDB, previousLogDB := DB, LOG_DB
			previousType, previousLogType := common.MainDatabaseType(), common.LogDatabaseType()
			DB, LOG_DB = db, db
			common.SetDatabaseTypes(common.DatabaseType(dialect), common.DatabaseType(dialect))
			initCol()
			common.OptionMapRWMutex.Lock()
			if common.OptionMap == nil {
				common.OptionMap = map[string]string{}
			}
			common.OptionMapRWMutex.Unlock()
			t.Cleanup(func() {
				assert.NoError(t, updateOptionMap(subscriptionGroupOrderOption, noOrder))
				DB, LOG_DB = previousDB, previousLogDB
				common.SetDatabaseTypes(previousType, previousLogType)
				initCol()
				assert.NoError(t, sqlDB.Close())
			})
			require.NoError(t, db.AutoMigrate(&User{}, &SubscriptionPlan{}, &UserSubscription{}))

			run := fmt.Sprintf("%d", time.Now().UnixNano())
			var userIds, planIds []int
			t.Cleanup(func() {
				assert.NoError(t, db.Where("user_id IN ?", userIds).Delete(&UserSubscription{}).Error)
				assert.NoError(t, db.Where("id IN ?", planIds).Delete(&SubscriptionPlan{}).Error)
				assert.NoError(t, db.Unscoped().Where("id IN ?", userIds).Delete(&User{}).Error)
			})
			newUser := func(t *testing.T, group string) *User {
				tag := fmt.Sprintf("%s%d", run[len(run)-6:], len(userIds))
				user := &User{Username: "go-" + tag, AffCode: "go" + tag, Role: common.RoleCommonUser,
					Status: common.UserStatusEnabled, Group: group}
				require.NoError(t, db.Create(user).Error)
				userIds = append(userIds, user.Id)
				return user
			}
			groupOf := func(t *testing.T, user *User) string {
				group, err := GetUserGroup(user.Id, true)
				require.NoError(t, err)
				return group
			}
			// Every subscription here names "low" as the group to go to at its end.
			addSubscription := func(t *testing.T, user *User, upgradeGroup string, endTime int64) *UserSubscription {
				sub := &UserSubscription{UserId: user.Id, StartTime: endTime - 3600, EndTime: endTime, Status: "active",
					UpgradeGroup: upgradeGroup, DowngradeGroup: "low"}
				require.NoError(t, db.Create(sub).Error)
				return sub
			}

			creations := []struct {
				name      string
				order     string
				group     string
				planGroup string
				wantGroup string
				wantPrev  string
			}{
				{"without an order a plan of a lower group moves the user to it", noOrder, "high", "mid", "mid", "high"},
				{"a plan of a lower group leaves the user's group", ordered, "high", "mid", "high", ""},
				{"a plan of a higher group moves the user up", ordered, "low", "high", "high", "low"},
				{"a user's group the order does not name is moved as before", ordered, "partner", "mid", "mid", "partner"},
				{"a plan's group the order does not name is given as before", ordered, "high", "partner", "partner", "high"},
			}
			for _, tc := range creations {
				t.Run("creating: "+tc.name, func(t *testing.T) {
					require.NoError(t, updateOptionMap(subscriptionGroupOrderOption, tc.order))
					user := newUser(t, tc.group)
					plan := &SubscriptionPlan{Title: "Plan of " + tc.planGroup, DurationUnit: SubscriptionDurationMonth,
						DurationValue: 1, Enabled: true, UpgradeGroup: tc.planGroup, DowngradeGroup: "low"}
					require.NoError(t, db.Create(plan).Error)
					planIds = append(planIds, plan.Id)

					var sub *UserSubscription
					require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
						var err error
						sub, err = CreateUserSubscriptionFromPlanTx(tx, user.Id, plan, "admin")
						return err
					}))
					assert.Equal(t, tc.wantGroup, groupOf(t, user))
					assert.Equal(t, tc.planGroup, sub.UpgradeGroup, "the subscription keeps its plan's group")
					assert.Equal(t, tc.wantPrev, sub.PrevUserGroup)
				})
			}

			endings := []struct {
				name      string
				order     string
				group     string   // the user's group when the subscriptions end
				ending    []string // the upgrade groups of the subscriptions that end, in the order they end
				remaining []string // the upgrade groups of the subscriptions still active
				want      string
			}{
				{"the higher of two ends: the user falls to the remaining one's group", ordered, "high", []string{"high"}, []string{"mid"}, "mid"},
				{"the lower of two ends: the user keeps the higher group", ordered, "high", []string{"mid"}, []string{"high"}, "high"},
				{"without an order the higher of two ends and the group stays", noOrder, "high", []string{"high"}, []string{"mid"}, "high"},
				{"without an order the lower of two ends and the group stays", noOrder, "high", []string{"mid"}, []string{"high"}, "high"},
				{"the last one ends below the user's group: the group stays", ordered, "high", []string{"mid"}, nil, "high"},
				{"the last one ends in the user's group: the user goes to its end group", ordered, "mid", []string{"mid"}, nil, "low"},
				{"without an order the last one ends below the user's group: the user goes to its end group", noOrder, "high", []string{"mid"}, nil, "low"},
				{"a group the order does not name stays while another subscription remains", ordered, "partner", []string{"high"}, []string{"mid"}, "partner"},
				{"a group the order does not name goes to the last one's end group as before", ordered, "partner", []string{"mid"}, nil, "low"},
				{"a remaining group the order does not name keeps the user's group as before", ordered, "mid", []string{"mid"}, []string{"partner"}, "mid"},
				{"one below the user's group ends while another remains: the group it did not give stays", ordered, "high", []string{"low"}, []string{"mid"}, "high"},
				{"one the order does not name ends while another remains: the group it did not give stays", ordered, "high", []string{"partner"}, []string{"mid"}, "high"},
				{"a user below the remaining one's group is moved up to it", ordered, "low", []string{"high"}, []string{"mid"}, "mid"},
				{"two end together and the higher gave the user's group: the user goes to the end group", ordered, "high", []string{"high", "mid"}, nil, "low"},
				{"two end together while a third remains: the user falls to its group", ordered, "high", []string{"mid", "high"}, []string{"low"}, "low"},
			}
			for _, tc := range endings {
				t.Run("expiring: "+tc.name, func(t *testing.T) {
					require.NoError(t, updateOptionMap(subscriptionGroupOrderOption, tc.order))
					user := newUser(t, tc.group)
					now := GetDBTimestamp()
					for i, group := range tc.ending {
						addSubscription(t, user, group, now-100+int64(i))
					}
					for _, group := range tc.remaining {
						addSubscription(t, user, group, now+3600)
					}
					_, err := ExpireDueSubscriptions(0)
					require.NoError(t, err)
					assert.Equal(t, tc.want, groupOf(t, user))
				})
				if len(tc.ending) != 1 {
					continue
				}
				// An administrator ends one subscription early, or deletes it while
				// it is still stored as active.
				for _, admin := range []struct {
					name string
					end  func(int) (*common.Message, error)
				}{
					{"invalidating", AdminInvalidateUserSubscription},
					{"deleting", AdminDeleteUserSubscription},
				} {
					t.Run(admin.name+": "+tc.name, func(t *testing.T) {
						require.NoError(t, updateOptionMap(subscriptionGroupOrderOption, tc.order))
						user := newUser(t, tc.group)
						now := GetDBTimestamp()
						ending := addSubscription(t, user, tc.ending[0], now+3600)
						for _, group := range tc.remaining {
							addSubscription(t, user, group, now+3600)
						}
						_, err := admin.end(ending.Id)
						require.NoError(t, err)
						assert.Equal(t, tc.want, groupOf(t, user))
					})
				}
			}
		})
	}
}
