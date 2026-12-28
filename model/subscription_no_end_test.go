package model

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// A plan of the duration unit "none" has no end date. Its subscription is
// stored with end_time 0, is active wherever a subscription is asked for, is
// never ended or refilled by the clock, and is consumed after every
// subscription that has an end. It ends, with the status "exhausted", when its
// units are spent: at the settlement that leaves none, or at a reservation
// that does not fit what is left, which then goes to the user's balance. Units
// that come back afterwards go to the balance too. The user's group is handled
// as at an expiry. A subscription that has an end behaves as it always did.
func TestSubscriptionWithNoEndDateDatabaseMatrix(t *testing.T) {
	const noEnd, spent = "none", "exhausted"
	const returnedLog = "Subscription ended, plan: %[2]s, unused quota added to the balance: %[1]s"
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(filepath.Join(t.TempDir(), "no-end.db"))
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
				assert.NoError(t, updateOptionMap(subscriptionGroupOrderOption, `[]`))
				assert.NoError(t, PurgeSubscriptionPlanCache())
				DB, LOG_DB = previousDB, previousLogDB
				common.SetDatabaseTypes(previousType, previousLogType)
				initCol()
				assert.NoError(t, sqlDB.Close())
			})
			require.NoError(t, db.AutoMigrate(&User{}, &Log{}, &TopUp{}, &SubscriptionPlan{}, &SubscriptionOrder{},
				&UserSubscription{}, &SubscriptionPreConsumeRecord{}))
			require.NoError(t, PurgeSubscriptionPlanCache())
			require.NoError(t, updateOptionMap(subscriptionGroupOrderOption, `[]`))

			run := fmt.Sprintf("%d", time.Now().UnixNano())
			var userIds, planIds []int
			t.Cleanup(func() {
				assert.NoError(t, db.Where("user_id IN ?", userIds).Delete(&SubscriptionPreConsumeRecord{}).Error)
				assert.NoError(t, db.Where("user_id IN ?", userIds).Delete(&UserSubscription{}).Error)
				assert.NoError(t, db.Where("user_id IN ?", userIds).Delete(&SubscriptionOrder{}).Error)
				assert.NoError(t, db.Where("user_id IN ?", userIds).Delete(&TopUp{}).Error)
				assert.NoError(t, db.Where("user_id IN ?", userIds).Delete(&Log{}).Error)
				assert.NoError(t, db.Where("id IN ?", planIds).Delete(&SubscriptionPlan{}).Error)
				assert.NoError(t, db.Unscoped().Where("id IN ?", userIds).Delete(&User{}).Error)
			})
			newUser := func(t *testing.T, group string, quota int) *User {
				tag := fmt.Sprintf("%s%d", run[len(run)-6:], len(userIds))
				user := &User{Username: "ne-" + tag, AffCode: "ne" + tag, Role: common.RoleCommonUser,
					Status: common.UserStatusEnabled, Group: group, Quota: quota}
				require.NoError(t, db.Create(user).Error)
				userIds = append(userIds, user.Id)
				return user
			}
			newPlan := func(t *testing.T, plan SubscriptionPlan) *SubscriptionPlan {
				plan.Enabled = true
				if plan.Title == "" {
					plan.Title = fmt.Sprintf("Plan %d", len(planIds))
				}
				require.NoError(t, db.Create(&plan).Error)
				planIds = append(planIds, plan.Id)
				return &plan
			}
			noEndPlan := func(t *testing.T, total int64) *SubscriptionPlan {
				return newPlan(t, SubscriptionPlan{DurationUnit: noEnd, TotalAmount: total, QuotaResetPeriod: SubscriptionResetNever})
			}
			monthlyPlan := func(t *testing.T, total int64) *SubscriptionPlan {
				return newPlan(t, SubscriptionPlan{DurationUnit: SubscriptionDurationMonth, DurationValue: 1, TotalAmount: total,
					QuotaResetPeriod: SubscriptionResetNever})
			}
			grant := func(t *testing.T, user *User, plan *SubscriptionPlan) *UserSubscription {
				var sub *UserSubscription
				require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
					var err error
					sub, err = CreateUserSubscriptionFromPlanTx(tx, user.Id, plan, "admin")
					return err
				}))
				return sub
			}
			reload := func(t *testing.T, sub *UserSubscription) UserSubscription {
				var row UserSubscription
				require.NoError(t, db.Where("id = ?", sub.Id).First(&row).Error)
				return row
			}
			balanceOf := func(t *testing.T, user *User) int {
				quota, err := GetUserQuota(user.Id, true)
				require.NoError(t, err)
				return quota
			}
			groupOf := func(t *testing.T, user *User) string {
				group, err := GetUserGroup(user.Id, true)
				require.NoError(t, err)
				return group
			}
			requests := 0
			reserve := func(user *User, amount int64) (string, *SubscriptionPreConsumeResult, error) {
				requests++
				requestId := fmt.Sprintf("ne-%s-%d", run, requests)
				res, err := PreConsumeUserSubscription(requestId, user.Id, "model", 0, amount)
				return requestId, res, err
			}
			returnedLogs := func(t *testing.T, user *User) []string {
				var contents []string
				require.NoError(t, db.Model(&Log{}).Where("user_id = ? AND type = ?", user.Id, LogTypeSystem).
					Order("id asc").Pluck("content", &contents).Error)
				return contents
			}

			t.Run("a plan with no end date and no units makes no subscription", func(t *testing.T) {
				user := newUser(t, "default", 0)
				plan := newPlan(t, SubscriptionPlan{DurationUnit: noEnd, TotalAmount: 0})
				err := db.Transaction(func(tx *gorm.DB) error {
					_, err := CreateUserSubscriptionFromPlanTx(tx, user.Id, plan, "admin")
					return err
				})
				require.ErrorContains(t, err, "total_amount must be > 0")
				active, err := HasActiveUserSubscription(user.Id)
				require.NoError(t, err)
				assert.False(t, active)
			})

			t.Run("every way of making a subscription stores no end and no reset, and the purchase limit counts", func(t *testing.T) {
				user := newUser(t, "default", int(20*common.QuotaPerUnit))
				plan := newPlan(t, SubscriptionPlan{Title: "No end " + run, DurationUnit: noEnd, TotalAmount: 1000,
					QuotaResetPeriod: SubscriptionResetNever, PriceAmount: 1, MaxPurchasePerUser: 3})

				order := &SubscriptionOrder{UserId: user.Id, PlanId: plan.Id, Money: 1, TradeNo: "ne-order-" + run,
					PaymentMethod: "alipay", PaymentProvider: PaymentProviderEpay, Status: common.TopUpStatusPending, CreateTime: time.Now().Unix()}
				require.NoError(t, order.Insert())
				require.NoError(t, CompleteSubscriptionOrder(order.TradeNo, "", PaymentProviderEpay, "alipay"))
				require.NoError(t, PurchaseSubscriptionWithBalance(user.Id, plan.Id))
				_, err := AdminBindSubscription(user.Id, plan.Id, "")
				require.NoError(t, err)

				var subs []UserSubscription
				require.NoError(t, db.Where("user_id = ?", user.Id).Order("id asc").Find(&subs).Error)
				require.Len(t, subs, 3)
				for _, sub := range subs {
					assert.Zero(t, sub.EndTime, "%s: no end time is stored", sub.Source)
					assert.Equal(t, "active", sub.Status, sub.Source)
					assert.EqualValues(t, 1000, sub.AmountTotal, sub.Source)
					assert.Zero(t, sub.AmountUsed, sub.Source)
					assert.Zero(t, sub.NextResetTime, "%s: no reset time", sub.Source)
					assert.Zero(t, sub.LastResetTime, sub.Source)
				}
				assert.Equal(t, []string{"order", PaymentMethodBalance, "admin"}, []string{subs[0].Source, subs[1].Source, subs[2].Source})

				_, err = AdminBindSubscription(user.Id, plan.Id, "")
				require.ErrorContains(t, err, "Purchase limit for this plan has been reached")
			})

			t.Run("it is active wherever a subscription is asked for, and the clock neither ends nor refills it", func(t *testing.T) {
				user := newUser(t, "default", 0)
				plan := newPlan(t, SubscriptionPlan{DurationUnit: noEnd, TotalAmount: 100, QuotaResetPeriod: SubscriptionResetNever,
					AllowWalletOverflow: common.GetPointer(false)})
				sub := grant(t, user, plan)
				// Bought long ago, and its plan was given a refill since.
				longAgo := time.Now().AddDate(-30, 0, 0).Unix()
				require.NoError(t, db.Model(&UserSubscription{}).Where("id = ?", sub.Id).Update("start_time", longAgo).Error)
				require.NoError(t, db.Model(&SubscriptionPlan{}).Where("id = ?", plan.Id).Update("quota_reset_period", SubscriptionResetDaily).Error)
				require.NoError(t, PurgeSubscriptionPlanCache())

				active, err := HasActiveUserSubscription(user.Id)
				require.NoError(t, err)
				assert.True(t, active)
				summaries, err := GetAllActiveUserSubscriptions(user.Id)
				require.NoError(t, err)
				require.Len(t, summaries, 1)
				assert.Equal(t, sub.Id, summaries[0].Subscription.Id)
				assert.Zero(t, summaries[0].Subscription.EndTime)
				overflow, err := UserActiveSubscriptionsAllowWalletOverflow(user.Id)
				require.NoError(t, err)
				assert.False(t, overflow, "its wallet rule holds while it is active")

				_, res, err := reserve(user, 40)
				require.NoError(t, err)
				assert.Equal(t, sub.Id, res.UserSubscriptionId)
				assert.True(t, res.NoEndDate)

				_, err = ExpireDueSubscriptions(0)
				require.NoError(t, err)
				_, err = ResetDueSubscriptions(0)
				require.NoError(t, err)
				row := reload(t, sub)
				assert.Equal(t, "active", row.Status)
				assert.Zero(t, row.EndTime)
				assert.EqualValues(t, 40, row.AmountUsed, "nothing refilled it")
				assert.Zero(t, row.NextResetTime)
				assert.Zero(t, row.LastResetTime)
			})

			t.Run("it is consumed after every subscription that has an end, the oldest first", func(t *testing.T) {
				user := newUser(t, "default", 0)
				older := grant(t, user, noEndPlan(t, 10))
				newer := grant(t, user, noEndPlan(t, 10))
				monthly := grant(t, user, monthlyPlan(t, 10))

				for _, step := range []struct {
					amount int64
					want   *UserSubscription
				}{
					{6, monthly}, // the one that ends comes first, although it was bought last
					{6, older},   // 4 are left on the monthly one, which stays
					{3, monthly}, // and is asked first again
					{5, newer},   // 1 and 4 are left: the older one without an end ends here
				} {
					_, res, err := reserve(user, step.amount)
					require.NoError(t, err)
					assert.Equal(t, step.want.Id, res.UserSubscriptionId, "a reservation of %d", step.amount)
				}
				assert.Equal(t, "active", reload(t, monthly).Status, "a remainder too small never ends a subscription that has an end")
				assert.EqualValues(t, 9, reload(t, monthly).AmountUsed)
				assert.Equal(t, spent, reload(t, older).Status)
				assert.Equal(t, 4, balanceOf(t, user))
				assert.EqualValues(t, 5, reload(t, newer).AmountUsed)

				listed, err := GetAllUserSubscriptions(user.Id)
				require.NoError(t, err)
				require.Len(t, listed, 3)
				assert.Equal(t, []int{newer.Id, monthly.Id, older.Id},
					[]int{listed[0].Subscription.Id, listed[1].Subscription.Id, listed[2].Subscription.Id},
					"the one with no end is listed first, as the one that ends last")
			})

			t.Run("the settlement that spends the last unit ends it, one unit short does not", func(t *testing.T) {
				user := newUser(t, "default", 0)
				sub := grant(t, user, noEndPlan(t, 100))
				_, res, err := reserve(user, 60)
				require.NoError(t, err)
				require.Equal(t, sub.Id, res.UserSubscriptionId)

				applied, err := SettleUserSubscriptionDelta(sub.Id, 39)
				require.NoError(t, err)
				assert.EqualValues(t, 39, applied)
				row := reload(t, sub)
				assert.Equal(t, "active", row.Status, "one unit is left")
				assert.Zero(t, row.EndTime)

				before := GetDBTimestamp()
				applied, err = SettleUserSubscriptionDelta(sub.Id, 5)
				require.NoError(t, err)
				assert.EqualValues(t, 1, applied, "a settlement never charges more than is left")
				row = reload(t, sub)
				assert.Equal(t, spent, row.Status)
				assert.EqualValues(t, 100, row.AmountUsed)
				assert.InDelta(t, before, row.EndTime, 5, "its end time is the moment it ended")
				assert.Zero(t, balanceOf(t, user), "nothing was left to return")
				assert.Empty(t, returnedLogs(t, user))

				active, err := HasActiveUserSubscription(user.Id)
				require.NoError(t, err)
				assert.False(t, active)
				_, _, err = reserve(user, 1)
				require.ErrorContains(t, err, "no active subscription")
			})

			t.Run("a reservation of the last units ends nothing until it is settled, and a refund leaves it whole", func(t *testing.T) {
				user := newUser(t, "default", 0)
				sub := grant(t, user, noEndPlan(t, 100))

				requestId, _, err := reserve(user, 100)
				require.NoError(t, err)
				row := reload(t, sub)
				assert.Equal(t, "active", row.Status, "the request is not settled yet")
				assert.EqualValues(t, 100, row.AmountUsed)

				require.NoError(t, RefundSubscriptionPreConsume(requestId))
				row = reload(t, sub)
				assert.Equal(t, "active", row.Status)
				assert.Zero(t, row.EndTime)
				assert.Zero(t, row.AmountUsed, "the units are back on it")
				assert.Zero(t, balanceOf(t, user))

				// The same reservation, settled as reserved, is the one that ends it.
				_, _, err = reserve(user, 100)
				require.NoError(t, err)
				applied, err := SettleUserSubscriptionDelta(sub.Id, 0)
				require.NoError(t, err)
				assert.Zero(t, applied)
				assert.Equal(t, spent, reload(t, sub).Status)
			})

			t.Run("a reservation that does not fit ends it and returns what is left to the balance, once", func(t *testing.T) {
				const total, used, left = int64(1000000), int64(750000), 250000
				user := newUser(t, "default", 7)
				plan := newPlan(t, SubscriptionPlan{Title: "Pack " + run, DurationUnit: noEnd, TotalAmount: total,
					QuotaResetPeriod: SubscriptionResetNever})
				sub := grant(t, user, plan)
				_, _, err := reserve(user, used)
				require.NoError(t, err)
				_, err = SettleUserSubscriptionDelta(sub.Id, -1)
				require.NoError(t, err)
				_, err = SettleUserSubscriptionDelta(sub.Id, 1)
				require.NoError(t, err)

				// Two requests at once, each larger than what is left. SQLite has
				// one writer at a time, so there they follow each other.
				errs := make([]error, 2)
				if dialect == "sqlite" {
					_, _, errs[0] = reserve(user, left+1)
					_, _, errs[1] = reserve(user, left+1)
				} else {
					ids := []string{"ne-race-a-" + run, "ne-race-b-" + run}
					var wg sync.WaitGroup
					for i := range errs {
						wg.Go(func() {
							_, errs[i] = PreConsumeUserSubscription(ids[i], user.Id, "model", 0, left+1)
						})
					}
					wg.Wait()
				}
				refusals := 0
				for _, err := range errs {
					require.Error(t, err)
					assert.Contains(t, err.Error(), "subscription")
					if errorsIsRemainderReturned(err) {
						refusals++
						assert.ErrorContains(t, err, "subscription quota insufficient")
					}
				}
				assert.Equal(t, 1, refusals, "one request ended it; the other found no subscription")

				row := reload(t, sub)
				assert.Equal(t, spent, row.Status)
				assert.EqualValues(t, total, row.AmountUsed, "nothing is left on it")
				assert.NotZero(t, row.EndTime)
				assert.Equal(t, 7+left, balanceOf(t, user), "the balance grew by exactly what was left")
				assert.Equal(t, []string{fmt.Sprintf(returnedLog, logger.FormatQuota(left), plan.Title)}, returnedLogs(t, user))
			})

			t.Run("units that come back after it ended go to the balance, and its row stays", func(t *testing.T) {
				user := newUser(t, "default", 0)
				plan := newPlan(t, SubscriptionPlan{Title: "Late " + run, DurationUnit: noEnd, TotalAmount: 100,
					QuotaResetPeriod: SubscriptionResetNever})
				sub := grant(t, user, plan)
				first, _, err := reserve(user, 70)
				require.NoError(t, err)
				second, _, err := reserve(user, 30)
				require.NoError(t, err)

				// A third request finds nothing left and ends it; nothing is returned yet.
				_, _, err = reserve(user, 1)
				require.ErrorContains(t, err, "subscription quota insufficient")
				assert.False(t, errorsIsRemainderReturned(err))
				ended := reload(t, sub)
				require.Equal(t, spent, ended.Status)
				assert.Zero(t, balanceOf(t, user))

				// The first request fails and is refunded, twice over.
				require.NoError(t, RefundSubscriptionPreConsume(first))
				require.NoError(t, RefundSubscriptionPreConsume(first))
				assert.Equal(t, 70, balanceOf(t, user))
				// The second settles 10 below its reservation, then is charged 4 more.
				applied, err := SettleUserSubscriptionDelta(sub.Id, -10)
				require.NoError(t, err)
				assert.Zero(t, applied, "nothing went back onto the ended row")
				applied, err = SettleUserSubscriptionDelta(sub.Id, 4)
				require.NoError(t, err)
				assert.Zero(t, applied)
				assert.Equal(t, 80, balanceOf(t, user))
				// A refund that reaches it as a plain delta is treated the same way.
				require.NoError(t, PostConsumeUserSubscriptionDelta(sub.Id, -5))
				assert.Equal(t, 85, balanceOf(t, user))
				assert.Error(t, RefundSubscriptionPreConsume("ne-unknown-"+run))
				_ = second

				after := reload(t, sub)
				assert.Equal(t, spent, after.Status)
				assert.Equal(t, ended.AmountUsed, after.AmountUsed, "the ended row is unchanged")
				assert.Equal(t, ended.EndTime, after.EndTime)
				assert.Equal(t, []string{
					fmt.Sprintf(returnedLog, logger.FormatQuota(70), plan.Title),
					fmt.Sprintf(returnedLog, logger.FormatQuota(10), plan.Title),
					fmt.Sprintf(returnedLog, logger.FormatQuota(5), plan.Title),
				}, returnedLogs(t, user))
			})

			// The group at the end is the expiry pass's: each case is run for a
			// monthly subscription that expires and for one with no end date
			// that is spent, and both must leave the user in the same group.
			const noOrder, ordered = `[]`, `["low","mid","high"]`
			endings := []struct {
				name      string
				order     string
				group     string   // the user's group when the subscription ends
				ending    string   // the upgrade group of the subscription that ends
				remaining []string // the upgrade groups of the subscriptions still active
				want      string
			}{
				{"its plan moved the user up: the user goes back at its end", noOrder, "high", "high", nil, "low"},
				{"another subscription that holds a group stays active: the group stays", noOrder, "high", "high", []string{"mid"}, "high"},
				{"the higher of two ends: the user falls to the remaining one's group", ordered, "high", "high", []string{"mid"}, "mid"},
				{"the lower of two ends: the user keeps the higher group", ordered, "high", "mid", []string{"high"}, "high"},
				{"the last one ends below the user's group: the group stays", ordered, "high", "mid", nil, "high"},
				{"the last one ends in the user's group: the user goes to its end group", ordered, "mid", "mid", nil, "low"},
				{"a group the order does not name goes to the last one's end group as before", ordered, "partner", "mid", nil, "low"},
				{"one below the user's group ends while another remains: the group it did not give stays", ordered, "high", "low", []string{"mid"}, "high"},
			}
			for _, tc := range endings {
				t.Run("group: "+tc.name, func(t *testing.T) {
					require.NoError(t, updateOptionMap(subscriptionGroupOrderOption, tc.order))
					t.Cleanup(func() { assert.NoError(t, updateOptionMap(subscriptionGroupOrderOption, noOrder)) })
					now := GetDBTimestamp()
					// The subscriptions that remain have no end date either.
					addRemaining := func(user *User) {
						for _, group := range tc.remaining {
							require.NoError(t, db.Create(&UserSubscription{UserId: user.Id, StartTime: now - 3600, Status: "active",
								AmountTotal: 100, UpgradeGroup: group, DowngradeGroup: "low"}).Error)
						}
					}

					expiring := newUser(t, tc.group, 0)
					require.NoError(t, db.Create(&UserSubscription{UserId: expiring.Id, StartTime: now - 3600, EndTime: now - 100,
						Status: "active", AmountTotal: 100, UpgradeGroup: tc.ending, DowngradeGroup: "low"}).Error)
					addRemaining(expiring)
					_, err := ExpireDueSubscriptions(0)
					require.NoError(t, err)
					require.Equal(t, tc.want, groupOf(t, expiring), "the monthly subscription that expires")

					spending := newUser(t, tc.group, 0)
					sub := &UserSubscription{UserId: spending.Id, StartTime: now - 3600, Status: "active",
						AmountTotal: 100, UpgradeGroup: tc.ending, DowngradeGroup: "low"}
					require.NoError(t, db.Create(sub).Error)
					addRemaining(spending)
					_, err = SettleUserSubscriptionDelta(sub.Id, 100)
					require.NoError(t, err)
					require.Equal(t, spent, reload(t, sub).Status)
					assert.Equal(t, tc.want, groupOf(t, spending), "the subscription with no end date that is spent")
				})
			}

			t.Run("group: a reservation that does not fit moves the group as its end does", func(t *testing.T) {
				user := newUser(t, "default", 0)
				plan := newPlan(t, SubscriptionPlan{DurationUnit: noEnd, TotalAmount: 10, QuotaResetPeriod: SubscriptionResetNever, UpgradeGroup: "high"})
				sub := grant(t, user, plan)
				require.Equal(t, "high", groupOf(t, user))
				require.Equal(t, "default", sub.PrevUserGroup)

				_, _, err := reserve(user, 11)
				require.ErrorContains(t, err, "subscription quota insufficient")
				assert.Equal(t, "default", groupOf(t, user), "back in the group held before the purchase")
				assert.Equal(t, 10, balanceOf(t, user))
			})

			t.Run("an administrator invalidates, deletes and resets it as any other", func(t *testing.T) {
				plan := newPlan(t, SubscriptionPlan{DurationUnit: noEnd, TotalAmount: 100, QuotaResetPeriod: SubscriptionResetNever, UpgradeGroup: "high"})

				user := newUser(t, "default", 0)
				sub := grant(t, user, plan)
				_, _, err := reserve(user, 30)
				require.NoError(t, err)
				result, err := AdminResetUserSubscriptionsByPlan(user.Id, plan.Id, true)
				require.NoError(t, err)
				assert.Equal(t, 1, result.ResetCount)
				row := reload(t, sub)
				assert.Zero(t, row.AmountUsed)
				assert.Zero(t, row.NextResetTime, "a reset computes no reset time for it")
				assert.Zero(t, row.LastResetTime)
				assert.Zero(t, row.EndTime)
				assert.Equal(t, "active", row.Status)
				_, _, err = reserve(user, 30)
				require.NoError(t, err)
				result, err = AdminResetPlanSubscriptions(plan.Id, false)
				require.NoError(t, err)
				assert.Equal(t, 1, result.ResetCount)
				assert.Zero(t, reload(t, sub).AmountUsed)

				before := common.GetTimestamp()
				_, err = AdminInvalidateUserSubscription(sub.Id)
				require.NoError(t, err)
				row = reload(t, sub)
				assert.Equal(t, "cancelled", row.Status)
				assert.InDelta(t, before, row.EndTime, 5)
				assert.Equal(t, "default", groupOf(t, user))
				active, err := HasActiveUserSubscription(user.Id)
				require.NoError(t, err)
				assert.False(t, active)

				other := newUser(t, "default", 0)
				deleted := grant(t, other, plan)
				require.Equal(t, "high", groupOf(t, other))
				_, err = AdminDeleteUserSubscription(deleted.Id)
				require.NoError(t, err)
				assert.Equal(t, "default", groupOf(t, other))
				var count int64
				require.NoError(t, db.Model(&UserSubscription{}).Where("id = ?", deleted.Id).Count(&count).Error)
				assert.Zero(t, count)
			})

			t.Run("a monthly subscription lives as it always did", func(t *testing.T) {
				user := newUser(t, "default", 0)
				plan := newPlan(t, SubscriptionPlan{DurationUnit: SubscriptionDurationMonth, DurationValue: 1, TotalAmount: 100,
					QuotaResetPeriod: SubscriptionResetNever, UpgradeGroup: "high"})
				start := time.Unix(GetDBTimestamp(), 0)
				sub := grant(t, user, plan)
				assert.InDelta(t, start.AddDate(0, 1, 0).Unix(), sub.EndTime, 5)
				assert.Equal(t, "high", groupOf(t, user))

				// It is spent to the last unit and stays active to its end.
				requestId, res, err := reserve(user, 60)
				require.NoError(t, err)
				assert.False(t, res.NoEndDate)
				applied, err := SettleUserSubscriptionDelta(sub.Id, 70)
				require.NoError(t, err)
				assert.EqualValues(t, 40, applied)
				_, _, err = reserve(user, 1)
				require.ErrorContains(t, err, "subscription quota insufficient")
				assert.False(t, errorsIsRemainderReturned(err))
				row := reload(t, sub)
				assert.Equal(t, "active", row.Status)
				assert.Equal(t, sub.EndTime, row.EndTime)
				assert.EqualValues(t, 100, row.AmountUsed)
				assert.Equal(t, "high", groupOf(t, user))

				// Its time runs out: the expiry pass ends it and returns the group.
				require.NoError(t, db.Model(&UserSubscription{}).Where("id = ?", sub.Id).Update("end_time", GetDBTimestamp()-10).Error)
				expired, err := ExpireDueSubscriptions(0)
				require.NoError(t, err)
				assert.GreaterOrEqual(t, expired, 1)
				assert.Equal(t, "expired", reload(t, sub).Status)
				assert.Equal(t, "default", groupOf(t, user))

				// A refund after its end goes back onto its row, not to the balance.
				require.NoError(t, RefundSubscriptionPreConsume(requestId))
				assert.EqualValues(t, 40, reload(t, sub).AmountUsed)
				assert.Zero(t, balanceOf(t, user))
				assert.Empty(t, returnedLogs(t, user))
			})
		})
	}
}

// errorsIsRemainderReturned reports whether a refused reservation says that a
// subscription with no end date ended and returned what it held.
func errorsIsRemainderReturned(err error) bool {
	return err != nil && strings.Contains(err.Error(), "a subscription with no time limit ended and what it held was added to the balance")
}
