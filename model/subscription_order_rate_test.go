package model

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// A plan order keeps the top-up price (payment currency per US dollar) in
// effect when it was placed, on the order and on its order history row, so a
// later change of the price does not change what the history says was paid.
// A row written before the price was kept has none, and completing its order
// gives it none.
func TestPlanOrderKeepsTopUpPriceDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(filepath.Join(t.TempDir(), "plan-rate.db"))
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
			previousPrice := operation_setting.Price
			DB, LOG_DB = db, db
			common.SetDatabaseTypes(common.DatabaseType(dialect), common.DatabaseType(dialect))
			initCol()
			t.Cleanup(func() {
				DB, LOG_DB = previousDB, previousLogDB
				common.SetDatabaseTypes(previousType, previousLogType)
				operation_setting.Price = previousPrice
				initCol()
				assert.NoError(t, sqlDB.Close())
			})
			require.NoError(t, db.AutoMigrate(&User{}, &Log{}, &TopUp{}, &SubscriptionPlan{}, &SubscriptionOrder{}, &UserSubscription{}))

			run := fmt.Sprintf("%d", time.Now().UnixNano())
			user := User{Username: "plan-rate-" + run[len(run)-6:], AffCode: "pr" + run[len(run)-6:],
				Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default"}
			require.NoError(t, db.Create(&user).Error)
			plan := SubscriptionPlan{Title: "Rate Plan", PriceAmount: 50, Currency: "USD",
				DurationUnit: SubscriptionDurationMonth, DurationValue: 1, Enabled: true, TotalAmount: 1000}
			require.NoError(t, db.Create(&plan).Error)
			require.NoError(t, PurgeSubscriptionPlanCache())
			t.Cleanup(func() {
				assert.NoError(t, PurgeSubscriptionPlanCache())
				assert.NoError(t, db.Where("user_id = ?", user.Id).Delete(&TopUp{}).Error)
				assert.NoError(t, db.Where("user_id = ?", user.Id).Delete(&SubscriptionOrder{}).Error)
				assert.NoError(t, db.Where("user_id = ?", user.Id).Delete(&UserSubscription{}).Error)
				assert.NoError(t, db.Where("user_id = ?", user.Id).Delete(&Log{}).Error)
				assert.NoError(t, db.Delete(&plan).Error)
				assert.NoError(t, db.Unscoped().Delete(&user).Error)
			})
			historyRow := func(tradeNo string) *TopUp {
				var row TopUp
				require.NoError(t, db.Where("trade_no = ?", tradeNo).First(&row).Error)
				return &row
			}

			operation_setting.Price = 91234.5
			order := &SubscriptionOrder{UserId: user.Id, PlanId: plan.Id, Money: 50, TradeNo: "plan-rate-" + run,
				PaymentMethod: "alipay", PaymentProvider: PaymentProviderEpay, Status: common.TopUpStatusPending, CreateTime: time.Now().Unix()}
			require.NoError(t, order.Insert())
			assert.InDelta(t, 91234.5, GetSubscriptionOrderByTradeNo(order.TradeNo).TopupPrice, 0.000001)
			assert.InDelta(t, 91234.5, historyRow(order.TradeNo).TopupPrice, 0.000001)

			operation_setting.Price = 120000
			require.NoError(t, CompleteSubscriptionOrder(order.TradeNo, "", PaymentProviderEpay, "alipay"))
			row := historyRow(order.TradeNo)
			assert.Equal(t, common.TopUpStatusSuccess, row.Status)
			assert.InDelta(t, 91234.5, row.TopupPrice, 0.000001, "the price of the day of the order stays")
			assert.InDelta(t, 50, row.Money, 0.000001)

			// An order placed before the price was kept: no row and no price.
			legacy := SubscriptionOrder{UserId: user.Id, PlanId: plan.Id, Money: 50, TradeNo: "plan-rate-legacy-" + run,
				PaymentMethod: "alipay", PaymentProvider: PaymentProviderEpay, Status: common.TopUpStatusPending, CreateTime: time.Now().Unix()}
			require.NoError(t, db.Create(&legacy).Error)
			require.NoError(t, CompleteSubscriptionOrder(legacy.TradeNo, "", PaymentProviderEpay, "alipay"))
			assert.Zero(t, historyRow(legacy.TradeNo).TopupPrice, "a price the order never kept is not made up")
		})
	}
}
