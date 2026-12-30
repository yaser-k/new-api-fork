package service

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupSubscriptionSettleTables(t *testing.T) {
	t.Helper()
	truncate(t)
	require.NoError(t, model.DB.AutoMigrate(&model.SubscriptionPlan{}, &model.SubscriptionPreConsumeRecord{}))
	t.Cleanup(func() {
		model.DB.Exec("DELETE FROM subscription_pre_consume_records")
		model.DB.Exec("DELETE FROM subscription_plans")
		_ = model.PurgeSubscriptionPlanCache()
	})
}

func seedSubscriptionPlanAndInstance(t *testing.T, userID int, total int64, used int64, allowWalletOverflow bool, endOffset time.Duration) *model.UserSubscription {
	t.Helper()
	plan := &model.SubscriptionPlan{
		Title:               fmt.Sprintf("Plan-%d", total),
		DurationUnit:        model.SubscriptionDurationDay,
		DurationValue:       1,
		TotalAmount:         total,
		QuotaResetPeriod:    model.SubscriptionResetNever,
		AllowWalletOverflow: common.GetPointer(allowWalletOverflow),
		Enabled:             true,
	}
	require.NoError(t, model.DB.Create(plan).Error)

	now := model.GetDBTimestamp()
	sub := &model.UserSubscription{
		UserId:              userID,
		PlanId:              plan.Id,
		AmountTotal:         total,
		AmountUsed:          used,
		StartTime:           now,
		EndTime:             now + int64(endOffset.Seconds()),
		Status:              "active",
		AllowWalletOverflow: allowWalletOverflow,
	}
	require.NoError(t, model.DB.Create(sub).Error)
	return sub
}

func newBillingTestContext(t *testing.T) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	return c
}

// failWritesOn makes every update of one row fail until lift is called.
func failWritesOn(t *testing.T, table string, id int) (lift func()) {
	t.Helper()
	trigger := fmt.Sprintf("fail_%s_update_%d", table, id)
	require.NoError(t, model.DB.Exec(fmt.Sprintf(
		"CREATE TRIGGER %s BEFORE UPDATE ON %s WHEN OLD.id = %d BEGIN SELECT RAISE(ABORT, 'forced write failure'); END;",
		trigger, table, id)).Error)
	lift = func() { model.DB.Exec("DROP TRIGGER IF EXISTS " + trigger) }
	t.Cleanup(lift)
	return lift
}

// removeSubscriptionRow deletes a subscription's row and proves it is gone.
func removeSubscriptionRow(t *testing.T, id int) {
	t.Helper()
	require.NoError(t, model.DB.Where("id = ?", id).Delete(&model.UserSubscription{}).Error)
	var rows int64
	require.NoError(t, model.DB.Unscoped().Model(&model.UserSubscription{}).Where("id = ?", id).Count(&rows).Error)
	require.Zero(t, rows)
}

func TestSettleUserSubscriptionDelta(t *testing.T) {
	setupSubscriptionSettleTables(t)

	const userID = 901
	seedUser(t, userID, 0)

	t.Run("finite plan caps overrun and floors refund", func(t *testing.T) {
		sub := seedSubscriptionPlanAndInstance(t, userID, 100, 0, false, time.Hour)

		steps := []struct {
			name        string
			delta       int64
			wantApplied int64
			wantUsed    int64
		}{
			{name: "normal charge", delta: 40, wantApplied: 40, wantUsed: 40},
			{name: "overrun capped at total", delta: 75, wantApplied: 60, wantUsed: 100},
			{name: "full plan avoids int64 overflow", delta: math.MaxInt64, wantApplied: 0, wantUsed: 100},
			{name: "refund clamped at zero", delta: -500, wantApplied: -100, wantUsed: 0},
			{name: "zero delta is no-op", delta: 0, wantApplied: 0, wantUsed: 0},
		}

		for _, tc := range steps {
			applied, err := model.SettleUserSubscriptionDelta(sub.Id, tc.delta)
			require.NoError(t, err, tc.name)
			assert.Equal(t, tc.wantApplied, applied, tc.name)
			assert.Equal(t, tc.wantUsed, getSubscriptionUsed(t, sub.Id), tc.name)
		}
	})

	t.Run("unlimited plan saturates at MaxInt64 without overflow", func(t *testing.T) {
		sub := seedSubscriptionPlanAndInstance(t, userID, 0, math.MaxInt64-10, false, time.Hour)

		applied, err := model.SettleUserSubscriptionDelta(sub.Id, 100)
		require.NoError(t, err)
		assert.Equal(t, int64(10), applied)
		assert.Equal(t, int64(math.MaxInt64), getSubscriptionUsed(t, sub.Id))

		applied, err = model.SettleUserSubscriptionDelta(sub.Id, 1)
		require.NoError(t, err)
		assert.Zero(t, applied)
		assert.Equal(t, int64(math.MaxInt64), getSubscriptionUsed(t, sub.Id))
	})

	t.Run("invalid subscription id returns error", func(t *testing.T) {
		for _, id := range []int{0, -1} {
			applied, err := model.SettleUserSubscriptionDelta(id, 10)
			require.Error(t, err)
			assert.Zero(t, applied)
		}
	})
}

func TestBillingSessionSubscriptionSettleOverrunSwitchesPlanAndRejects(t *testing.T) {
	setupSubscriptionSettleTables(t)

	const (
		userID            = 902
		tokenID           = 902
		tokenInitialQuota = 40_000_000
		planTotal         = int64(15_000_000)
		preConsume        = 5_000
		actualQuota       = 2_250_375
		fullDelta         = int64(actualQuota - preConsume)
		requestsPerPlan   = 7
		lastAppliedDelta  = planTotal - int64(requestsPerPlan-1)*int64(actualQuota) - int64(preConsume)
		uncoveredPerPlan  = requestsPerPlan*actualQuota - int(planTotal)
	)

	seedUser(t, userID, 0)
	seedToken(t, tokenID, userID, "sk-sub-overrun-switch", tokenInitialQuota)
	subA := seedSubscriptionPlanAndInstance(t, userID, planTotal, 0, false, time.Hour)
	subB := seedSubscriptionPlanAndInstance(t, userID, planTotal, 0, false, 2*time.Hour)

	runRequest := func(seq int) (*relaycommon.RelayInfo, *types.NewAPIError) {
		c := newBillingTestContext(t)
		info := &relaycommon.RelayInfo{
			RequestId:       fmt.Sprintf("req-sub-overrun-%d", seq),
			UserId:          userID,
			TokenId:         tokenID,
			TokenKey:        "sk-sub-overrun-switch",
			OriginModelName: "test-model",
			UserSetting: dto.UserSetting{
				BillingPreference:   "subscription_first",
				QuotaWarningEnabled: common.GetPointer(false),
			},
		}
		if apiErr := PreConsumeBilling(c, preConsume, info); apiErr != nil {
			return info, apiErr
		}
		require.NoError(t, SettleBilling(c, info, actualQuota))
		return info, nil
	}

	// Requests 1..7 exhaust subscription A; request 7 caps at planTotal.
	for i := range requestsPerPlan {
		info, apiErr := runRequest(i + 1)
		require.Nil(t, apiErr, "request %d should succeed on sub A", i+1)
		assert.Equal(t, subA.Id, info.SubscriptionId)
		if i < requestsPerPlan-1 {
			assert.Equal(t, fullDelta, info.SubscriptionPostDelta)
		} else {
			assert.Equal(t, lastAppliedDelta, info.SubscriptionPostDelta)
			require.NoError(t, info.Billing.Settle(actualQuota), "repeated settle must be idempotent")
			assert.Equal(t, lastAppliedDelta, info.SubscriptionPostDelta)

			other := model.NewLogOther()
			appendBillingInfo(info, other)
			snap := other.Snapshot()
			assert.Equal(t, int64(preConsume)+lastAppliedDelta, snap["subscription_consumed"])
			assert.Equal(t, int64(0), snap["subscription_remain"])
			assert.Equal(t, planTotal, snap["subscription_used"])
			assert.Equal(t, int64(uncoveredPerPlan), snap["subscription_wallet_charged"])
		}
	}
	assert.Equal(t, planTotal, getSubscriptionUsed(t, subA.Id))
	assert.Zero(t, getSubscriptionUsed(t, subB.Id))
	assert.Equal(t, -uncoveredPerPlan, getUserQuota(t, userID), "the balance owes what plan A could not cover")

	// Requests 8..14 automatically switch to subscription B and exhaust it.
	for i := range requestsPerPlan {
		info, apiErr := runRequest(requestsPerPlan + i + 1)
		require.Nil(t, apiErr, "request %d should succeed on sub B", requestsPerPlan+i+1)
		assert.Equal(t, subB.Id, info.SubscriptionId)
		if i == requestsPerPlan-1 {
			assert.Equal(t, lastAppliedDelta, info.SubscriptionPostDelta)
		}
	}
	assert.Equal(t, planTotal, getSubscriptionUsed(t, subB.Id))

	// Request 15 is rejected at pre-consume because both plans are full and wallet overflow is disabled.
	_, apiErr := runRequest(2*requestsPerPlan + 1)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusForbidden, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCodeInsufficientUserQuota, apiErr.GetErrorCode())

	// Token quota still accounts for the full actual cost of all 14 completed requests.
	assert.Equal(t, tokenInitialQuota-2*requestsPerPlan*actualQuota, getTokenRemainQuota(t, tokenID))
	// So do the two plans and the balance together.
	assert.Equal(t, -2*uncoveredPerPlan, getUserQuota(t, userID))
}

func TestPostConsumeQuotaRejectsSubscriptionOverrun(t *testing.T) {
	setupSubscriptionSettleTables(t)

	const (
		userID      = 903
		tokenID     = 903
		tokenRemain = 10_000
	)
	seedUser(t, userID, 0)
	seedToken(t, tokenID, userID, "sk-sub-strict-post", tokenRemain)
	sub := seedSubscriptionPlanAndInstance(t, userID, 100, 90, false, time.Hour)

	info := &relaycommon.RelayInfo{
		UserId:         userID,
		TokenId:        tokenID,
		TokenKey:       "sk-sub-strict-post",
		BillingSource:  BillingSourceSubscription,
		SubscriptionId: sub.Id,
	}

	// PostConsumeQuota backs Realtime PreWssConsumeQuota and must stay strict.
	err := PostConsumeQuota(info, 25, 0, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "subscription used exceeds total")
	assert.Equal(t, int64(90), getSubscriptionUsed(t, sub.Id))
	assert.Zero(t, info.SubscriptionPostDelta)
	assert.Equal(t, tokenRemain, getTokenRemainQuota(t, tokenID))
}

func TestRecalculateTaskQuota_SubscriptionOverrunCapsPlan(t *testing.T) {
	setupSubscriptionSettleTables(t)
	ctx := context.Background()

	const (
		userID      = 904
		tokenID     = 904
		channelID   = 904
		preConsumed = 50
		actualQuota = 200
		tokenRemain = 500
	)

	seedUser(t, userID, 0)
	seedToken(t, tokenID, userID, "sk-sub-task-overrun", tokenRemain)
	seedChannel(t, channelID)
	sub := seedSubscriptionPlanAndInstance(t, userID, 1000, 950, false, time.Hour)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceSubscription, sub.Id)
	require.NoError(t, model.DB.Create(task).Error)

	RecalculateTaskQuota(ctx, task, actualQuota, common.NewMessage("subscription overrun settle"))

	assert.Equal(t, int64(1000), getSubscriptionUsed(t, sub.Id))
	assert.Equal(t, -(actualQuota - preConsumed - 50), getUserQuota(t, userID), "the balance owes what the plan could not cover")
	assert.Equal(t, actualQuota, task.Quota)
	assert.Equal(t, actualQuota, getTaskQuota(t, task.ID))
	assert.Equal(t, tokenRemain-(actualQuota-preConsumed), getTokenRemainQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, actualQuota, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, int64(actualQuota), getChannelUsedQuota(t, channelID))

	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeConsume, log.Type)
	assert.Equal(t, actualQuota-preConsumed, log.Quota)
	var other map[string]any
	require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
	assert.EqualValues(t, actualQuota-preConsumed-50, other["subscription_wallet_charged"])
}

func TestBillingSessionSubscriptionWithNoEndDate(t *testing.T) {
	setupSubscriptionSettleTables(t)

	const (
		planTotal   = int64(100)
		reservation = 100
	)
	// The literals keep this file compiling on a tree that has no such plan.
	seedNoEndDate := func(t *testing.T, userID int, used int64) *model.UserSubscription {
		t.Helper()
		sub := seedSubscriptionPlanAndInstance(t, userID, planTotal, used, false, time.Hour)
		require.NoError(t, model.DB.Model(&model.SubscriptionPlan{}).Where("id = ?", sub.PlanId).Update("duration_unit", "none").Error)
		require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", sub.Id).Update("end_time", 0).Error)
		return sub
	}
	loadSubscription := func(t *testing.T, id int) model.UserSubscription {
		t.Helper()
		var sub model.UserSubscription
		require.NoError(t, model.DB.Where("id = ?", id).First(&sub).Error)
		return sub
	}
	returnedLogRows := func(t *testing.T, userID int) int64 {
		t.Helper()
		var count int64
		require.NoError(t, model.LOG_DB.Model(&model.Log{}).
			Where("user_id = ? AND type = ? AND content LIKE ?", userID, model.LogTypeSystem, "%unused quota added to the balance%").
			Count(&count).Error)
		return count
	}
	newRequest := func(userID int, preference string, seq int) *relaycommon.RelayInfo {
		return &relaycommon.RelayInfo{
			RequestId:       fmt.Sprintf("req-no-end-%d-%d", userID, seq),
			UserId:          userID,
			TokenId:         userID,
			TokenKey:        fmt.Sprintf("sk-no-end-%d", userID),
			OriginModelName: "test-model",
			UserSetting: dto.UserSetting{
				BillingPreference:   preference,
				QuotaWarningEnabled: common.GetPointer(false),
			},
		}
	}

	// 60 units are left on the subscription and the request reserves 100.
	preferences := []struct {
		name        string
		userID      int
		preference  string
		balance     int
		wantEnded   bool
		wantSource  string
		wantBalance int
	}{
		{name: "subscription only is refused and the remainder is in the balance", userID: 911, preference: "subscription_only", balance: 1000, wantEnded: true, wantBalance: 1060},
		{name: "subscription first is refused when the balance with the remainder is short", userID: 912, preference: "subscription_first", balance: 0, wantEnded: true, wantBalance: 60},
		{name: "wallet only is refused and the subscription is untouched", userID: 913, preference: "wallet_only", balance: 50, wantBalance: 50},
		{name: "subscription first goes on from the balance", userID: 914, preference: "subscription_first", balance: 1000, wantEnded: true, wantSource: BillingSourceWallet, wantBalance: 960},
		{name: "wallet first asks the balance again once the remainder is in it", userID: 915, preference: "wallet_first", balance: 50, wantEnded: true, wantSource: BillingSourceWallet, wantBalance: 10},
		{name: "wallet first with enough balance leaves the subscription untouched", userID: 916, preference: "wallet_first", balance: 1000, wantSource: BillingSourceWallet, wantBalance: 900},
	}
	for _, tc := range preferences {
		t.Run("a reservation that does not fit: "+tc.name, func(t *testing.T) {
			truncate(t)
			seedUser(t, tc.userID, tc.balance)
			seedToken(t, tc.userID, tc.userID, fmt.Sprintf("sk-no-end-%d", tc.userID), 10_000)
			sub := seedNoEndDate(t, tc.userID, 40)

			info := newRequest(tc.userID, tc.preference, 1)
			apiErr := PreConsumeBilling(newBillingTestContext(t), reservation, info)

			if tc.wantSource == "" {
				require.NotNil(t, apiErr)
				assert.Equal(t, http.StatusForbidden, apiErr.StatusCode)
				assert.Equal(t, types.ErrorCodeInsufficientUserQuota, apiErr.GetErrorCode())
			} else {
				require.Nil(t, apiErr)
				assert.Equal(t, tc.wantSource, info.BillingSource)
			}
			assert.Equal(t, tc.wantBalance, getUserQuota(t, tc.userID))
			got := loadSubscription(t, sub.Id)
			if !tc.wantEnded {
				assert.Equal(t, "active", got.Status)
				assert.Zero(t, got.EndTime)
				assert.Equal(t, int64(40), got.AmountUsed)
				assert.Zero(t, returnedLogRows(t, tc.userID))
				return
			}
			assert.Equal(t, "exhausted", got.Status)
			assert.Positive(t, got.EndTime)
			assert.Equal(t, planTotal, got.AmountUsed, "nothing is left on the ended subscription")
			assert.Equal(t, int64(1), returnedLogRows(t, tc.userID))
		})
	}

	t.Run("a reservation of the last units ends nothing and its refund leaves the subscription whole", func(t *testing.T) {
		const userID = 921
		truncate(t)
		seedUser(t, userID, 0)
		seedToken(t, userID, userID, "sk-no-end-921", 10_000)
		sub := seedNoEndDate(t, userID, 0)

		info := newRequest(userID, "subscription_first", 1)
		c := newBillingTestContext(t)
		require.Nil(t, PreConsumeBilling(c, reservation, info))
		require.Equal(t, BillingSourceSubscription, info.BillingSource)
		reserved := loadSubscription(t, sub.Id)
		assert.Equal(t, "active", reserved.Status)
		assert.Equal(t, planTotal, reserved.AmountUsed)

		info.Billing.Refund(c)
		require.NoError(t, ShutdownAccounting(time.Minute))

		refunded := loadSubscription(t, sub.Id)
		assert.Equal(t, "active", refunded.Status)
		assert.Zero(t, refunded.EndTime)
		assert.Zero(t, refunded.AmountUsed)
		assert.Zero(t, getUserQuota(t, userID))
	})

	t.Run("the settlement of an exact reservation of the last units ends the subscription", func(t *testing.T) {
		const userID = 922
		truncate(t)
		seedUser(t, userID, 0)
		seedToken(t, userID, userID, "sk-no-end-922", 10_000)
		sub := seedNoEndDate(t, userID, 0)

		info := newRequest(userID, "subscription_first", 1)
		c := newBillingTestContext(t)
		require.Nil(t, PreConsumeBilling(c, reservation, info))
		require.NoError(t, SettleBilling(c, info, reservation))

		got := loadSubscription(t, sub.Id)
		assert.Equal(t, "exhausted", got.Status)
		assert.Positive(t, got.EndTime)
		assert.Equal(t, planTotal, got.AmountUsed)
		assert.Zero(t, getUserQuota(t, userID), "nothing was left to return")
		assert.Zero(t, returnedLogRows(t, userID))
	})

	t.Run("units a request returns after the subscription ended go to the balance", func(t *testing.T) {
		const userID = 923
		truncate(t)
		seedUser(t, userID, 0)
		seedToken(t, userID, userID, "sk-no-end-923", 10_000)
		sub := seedNoEndDate(t, userID, 0)

		// The first request holds 60 units while the second, which needs 50,
		// ends the subscription and returns the 40 that were left.
		first := newRequest(userID, "subscription_only", 1)
		c := newBillingTestContext(t)
		require.Nil(t, PreConsumeBilling(c, 60, first))
		second := newRequest(userID, "subscription_only", 2)
		require.NotNil(t, PreConsumeBilling(newBillingTestContext(t), 50, second))
		require.Equal(t, 40, getUserQuota(t, userID))

		first.Billing.Refund(c)
		require.NoError(t, ShutdownAccounting(time.Minute))

		assert.Equal(t, 100, getUserQuota(t, userID))
		got := loadSubscription(t, sub.Id)
		assert.Equal(t, "exhausted", got.Status)
		assert.Equal(t, planTotal, got.AmountUsed, "the ended row takes nothing back")
		assert.Equal(t, int64(2), returnedLogRows(t, userID))
	})
}

// A settlement above what the subscription still holds: the subscription pays
// what it held and the balance pays the rest, once.
func TestBillingSessionSettlementAboveSubscriptionRemainder(t *testing.T) {
	setupSubscriptionSettleTables(t)

	const (
		planTotal   = int64(1_000)
		usedBefore  = int64(900)
		reservation = 20
		actualQuota = 500
		tokenQuota  = 10_000
		covered     = planTotal - usedBefore // the reservation and 80 units of the difference
		uncovered   = actualQuota - int(covered)
	)
	seedPlan := func(t *testing.T, userID int, used int64, allowWalletOverflow bool, noEndDate bool) *model.UserSubscription {
		t.Helper()
		sub := seedSubscriptionPlanAndInstance(t, userID, planTotal, used, allowWalletOverflow, time.Hour)
		if noEndDate {
			require.NoError(t, model.DB.Model(&model.SubscriptionPlan{}).Where("id = ?", sub.PlanId).Update("duration_unit", "none").Error)
			require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", sub.Id).Update("end_time", 0).Error)
		}
		return sub
	}
	loadSubscription := func(t *testing.T, id int) model.UserSubscription {
		t.Helper()
		var sub model.UserSubscription
		require.NoError(t, model.DB.Where("id = ?", id).First(&sub).Error)
		return sub
	}
	reserve := func(t *testing.T, userID int, preference string, amount int) (*gin.Context, *relaycommon.RelayInfo) {
		t.Helper()
		seedToken(t, userID, userID, fmt.Sprintf("sk-sub-remainder-%d", userID), tokenQuota)
		info := &relaycommon.RelayInfo{
			RequestId:       fmt.Sprintf("req-sub-remainder-%d", userID),
			UserId:          userID,
			TokenId:         userID,
			TokenKey:        fmt.Sprintf("sk-sub-remainder-%d", userID),
			OriginModelName: "test-model",
			UserSetting: dto.UserSetting{
				BillingPreference:   preference,
				QuotaWarningEnabled: common.GetPointer(false),
			},
		}
		c := newBillingTestContext(t)
		require.Nil(t, PreConsumeBilling(c, amount, info))
		require.Equal(t, BillingSourceSubscription, info.BillingSource)
		return c, info
	}
	billingFields := func(info *relaycommon.RelayInfo) map[string]any {
		other := model.NewLogOther()
		appendBillingInfo(info, other)
		return other.Snapshot()
	}

	charged := []struct {
		name                string
		userID              int
		preference          string
		balance             int
		allowWalletOverflow bool
		noEndDate           bool
	}{
		{name: "a dated plan and a balance that can pay", userID: 931, preference: "subscription_first", balance: 10_000, allowWalletOverflow: true},
		{name: "a dated plan and an empty balance", userID: 932, preference: "subscription_first", allowWalletOverflow: true},
		{name: "a plan with no end date", userID: 933, preference: "subscription_first", balance: 10_000, allowWalletOverflow: true, noEndDate: true},
		{name: "a plan with no end date and an empty balance", userID: 934, preference: "subscription_first", allowWalletOverflow: true, noEndDate: true},
		{name: "the subscription only preference", userID: 935, preference: "subscription_only", balance: 10_000, allowWalletOverflow: true},
		{name: "a plan whose reservations never fall back to the balance", userID: 936, preference: "subscription_first", balance: 10_000},
	}
	for _, tc := range charged {
		t.Run(tc.name, func(t *testing.T) {
			truncate(t)
			seedUser(t, tc.userID, tc.balance)
			sub := seedPlan(t, tc.userID, usedBefore, tc.allowWalletOverflow, tc.noEndDate)
			c, info := reserve(t, tc.userID, tc.preference, reservation)

			// The counters below read the rows the settlement writes.
			require.Equal(t, usedBefore+reservation, getSubscriptionUsed(t, sub.Id))
			require.Equal(t, tc.balance, getUserQuota(t, tc.userID))
			require.Equal(t, tokenQuota-reservation, getTokenRemainQuota(t, tc.userID))

			require.NoError(t, SettleBilling(c, info, actualQuota))
			assertChargedOnce := func(step string) {
				chargedToSubscription := getSubscriptionUsed(t, sub.Id) - usedBefore
				chargedToBalance := tc.balance - getUserQuota(t, tc.userID)
				assert.Equal(t, covered, chargedToSubscription, step)
				assert.Equal(t, uncovered, chargedToBalance, step)
				assert.Equal(t, int64(actualQuota), chargedToSubscription+int64(chargedToBalance), step)
				assert.Equal(t, tokenQuota-actualQuota, getTokenRemainQuota(t, tc.userID), step)

				fields := billingFields(info)
				assert.Equal(t, int64(uncovered), fields["subscription_wallet_charged"], step)
				assert.Equal(t, int64(uncovered), fields["wallet_quota_deducted"], step)
				assert.Equal(t, covered-reservation, fields["subscription_post_delta"], step)
				assert.Equal(t, covered, fields["subscription_consumed"], step)
				assert.Equal(t, planTotal, fields["subscription_used"], step)
				assert.Equal(t, int64(0), fields["subscription_remain"], step)
			}
			assertChargedOnce("the settlement")

			require.NoError(t, info.Billing.Settle(actualQuota))
			assertChargedOnce("a second settlement")

			info.Billing.Refund(c)
			require.NoError(t, ShutdownAccounting(time.Minute))
			assertChargedOnce("a refund after the settlement")

			got := loadSubscription(t, sub.Id)
			if !tc.noEndDate {
				assert.Equal(t, "active", got.Status)
				assert.Positive(t, got.EndTime)
				return
			}
			assert.Equal(t, "exhausted", got.Status, "the plan with no end date ends at the settlement that spends its last unit")
			assert.Positive(t, got.EndTime)
		})
	}

	unchanged := []struct {
		name        string
		userID      int
		used        int64
		reservation int
		actualQuota int
		wantDelta   int64
	}{
		{name: "a settlement the subscription covers", userID: 941, used: 100, reservation: 20, actualQuota: 500, wantDelta: 480},
		{name: "a settlement that spends exactly the last unit", userID: 942, used: 480, reservation: 20, actualQuota: 520, wantDelta: 500},
		{name: "a settlement below the reservation", userID: 943, used: 100, reservation: 300, actualQuota: 100, wantDelta: -200},
	}
	for _, tc := range unchanged {
		t.Run("the balance is untouched by "+tc.name, func(t *testing.T) {
			const balance = 10_000
			truncate(t)
			seedUser(t, tc.userID, balance)
			sub := seedPlan(t, tc.userID, tc.used, true, false)
			c, info := reserve(t, tc.userID, "subscription_first", tc.reservation)
			require.Equal(t, tc.used+int64(tc.reservation), getSubscriptionUsed(t, sub.Id))

			require.NoError(t, SettleBilling(c, info, tc.actualQuota))

			usedAfter := tc.used + int64(tc.actualQuota)
			assert.Equal(t, usedAfter, getSubscriptionUsed(t, sub.Id))
			assert.Equal(t, balance, getUserQuota(t, tc.userID))
			assert.Equal(t, tokenQuota-tc.actualQuota, getTokenRemainQuota(t, tc.userID))
			// The row's billing fields, whole: nothing is added to a covered settlement.
			want, err := common.Marshal(map[string]any{
				"billing_source":            BillingSourceSubscription,
				"billing_preference":        "subscription_first",
				"subscription_id":           sub.Id,
				"subscription_pre_consumed": int64(tc.reservation),
				"subscription_post_delta":   tc.wantDelta,
				"subscription_plan_id":      sub.PlanId,
				"subscription_plan_title":   fmt.Sprintf("Plan-%d", planTotal),
				"subscription_total":        planTotal,
				"subscription_used":         usedAfter,
				"subscription_remain":       planTotal - usedAfter,
				"subscription_consumed":     int64(tc.actualQuota),
				"wallet_quota_deducted":     0,
			})
			require.NoError(t, err)
			got, err := common.Marshal(billingFields(info))
			require.NoError(t, err)
			assert.JSONEq(t, string(want), string(got))
		})
	}

	t.Run("requests in flight together are each charged in full", func(t *testing.T) {
		const (
			userID       = 951
			balance      = 50_000_000
			total        = int64(2_500_000)
			used         = int64(2_400_000)
			perReserve   = 2_000
			perActual    = 2_000_000
			inFlight     = 10
			wholeCost    = int64(inFlight * perActual)
			heldByPlan   = total - used
			tokenInitial = 1_000_000_000
		)
		truncate(t)
		seedUser(t, userID, balance)
		seedToken(t, userID, userID, "sk-sub-in-flight", tokenInitial)
		sub := seedSubscriptionPlanAndInstance(t, userID, total, used, true, time.Hour)
		require.NoError(t, model.DB.Model(&model.SubscriptionPlan{}).Where("id = ?", sub.PlanId).Update("duration_unit", "none").Error)
		require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", sub.Id).Update("end_time", 0).Error)

		// Every request has reserved before the first one settles.
		infos := make([]*relaycommon.RelayInfo, 0, inFlight)
		for i := range inFlight {
			info := &relaycommon.RelayInfo{
				RequestId:       fmt.Sprintf("req-sub-in-flight-%d", i),
				UserId:          userID,
				TokenId:         userID,
				TokenKey:        "sk-sub-in-flight",
				OriginModelName: "test-model",
				UserSetting: dto.UserSetting{
					BillingPreference:   "subscription_first",
					QuotaWarningEnabled: common.GetPointer(false),
				},
			}
			require.Nil(t, PreConsumeBilling(newBillingTestContext(t), perReserve, info), "request %d reserves from the subscription", i)
			require.Equal(t, BillingSourceSubscription, info.BillingSource)
			infos = append(infos, info)
		}
		require.Equal(t, used+int64(inFlight*perReserve), getSubscriptionUsed(t, sub.Id))
		require.Equal(t, balance, getUserQuota(t, userID))

		var rowsChargedToBalance int64
		for _, info := range infos {
			require.NoError(t, SettleBilling(newBillingTestContext(t), info, perActual))
			if units, ok := billingFields(info)["subscription_wallet_charged"].(int64); ok {
				rowsChargedToBalance += units
			}
		}

		got := loadSubscription(t, sub.Id)
		chargedToSubscription := got.AmountUsed - used
		chargedToBalance := int64(balance - getUserQuota(t, userID))
		assert.Equal(t, heldByPlan, chargedToSubscription, "the subscription paid what it held")
		assert.Equal(t, wholeCost-heldByPlan, chargedToBalance, "the balance paid the rest")
		assert.Equal(t, wholeCost, chargedToSubscription+chargedToBalance, "every unit of the cost is charged to the subscription or to the balance")
		assert.Equal(t, chargedToBalance, rowsChargedToBalance, "the rows say what the balance paid")
		assert.Equal(t, tokenInitial-int(wholeCost), getTokenRemainQuota(t, userID))
		assert.Equal(t, "exhausted", got.Status)
		assert.Positive(t, got.EndTime)
	})

	t.Run("the balance is charged through batched writes too", func(t *testing.T) {
		const userID, balance = 952, 10_000
		truncate(t)
		seedUser(t, userID, balance)
		sub := seedPlan(t, userID, usedBefore, true, false)
		c, info := reserve(t, userID, "subscription_first", reservation)

		common.BatchUpdateEnabled = true
		t.Cleanup(func() {
			model.FlushBatchUpdates()
			common.BatchUpdateEnabled = false
		})
		require.NoError(t, SettleBilling(c, info, actualQuota))
		assert.Equal(t, planTotal, getSubscriptionUsed(t, sub.Id))
		assert.Equal(t, balance, getUserQuota(t, userID), "the charge waits in the batch")
		assert.Equal(t, int64(uncovered), billingFields(info)["subscription_wallet_charged"])

		model.FlushBatchUpdates()
		assert.Equal(t, balance-uncovered, getUserQuota(t, userID))
		assert.Equal(t, tokenQuota-actualQuota, getTokenRemainQuota(t, userID))
	})

	t.Run("a settlement repeated after its key quota write failed charges the balance once", func(t *testing.T) {
		const userID, balance = 961, 10_000
		truncate(t)
		seedUser(t, userID, balance)
		sub := seedPlan(t, userID, usedBefore, true, false)
		c, info := reserve(t, userID, "subscription_first", reservation)

		lift := failWritesOn(t, "tokens", userID)
		require.Error(t, SettleBilling(c, info, actualQuota))
		assert.Equal(t, planTotal, getSubscriptionUsed(t, sub.Id))
		assert.Equal(t, balance-uncovered, getUserQuota(t, userID))
		assert.Equal(t, tokenQuota-reservation, getTokenRemainQuota(t, userID), "the forced failure kept the key's quota as it was")

		lift()
		require.NoError(t, info.Billing.Settle(actualQuota))
		info.Billing.Refund(c)
		require.NoError(t, ShutdownAccounting(time.Minute))
		assert.Equal(t, planTotal, getSubscriptionUsed(t, sub.Id))
		assert.Equal(t, balance-uncovered, getUserQuota(t, userID))
		assert.Equal(t, int64(uncovered), billingFields(info)["subscription_wallet_charged"])
	})

	t.Run("a settlement repeated after its balance write failed completes once", func(t *testing.T) {
		const userID, balance = 962, 10_000
		truncate(t)
		seedUser(t, userID, balance)
		sub := seedPlan(t, userID, usedBefore, true, false)
		c, info := reserve(t, userID, "subscription_first", reservation)

		lift := failWritesOn(t, "users", userID)
		require.Error(t, SettleBilling(c, info, actualQuota))
		assert.Equal(t, planTotal, getSubscriptionUsed(t, sub.Id), "the subscription has paid its part")
		assert.Equal(t, balance, getUserQuota(t, userID), "the forced failure kept the balance as it was")
		fields := billingFields(info)
		assert.Equal(t, covered, fields["subscription_consumed"])
		assert.NotContains(t, fields, "subscription_wallet_charged")

		// The subscription's part is committed, so a refund gives nothing back.
		info.Billing.Refund(c)
		require.NoError(t, ShutdownAccounting(time.Minute))
		assert.Equal(t, planTotal, getSubscriptionUsed(t, sub.Id))

		lift()
		require.NoError(t, info.Billing.Settle(actualQuota))
		require.NoError(t, info.Billing.Settle(actualQuota))
		assert.Equal(t, planTotal, getSubscriptionUsed(t, sub.Id))
		assert.Equal(t, balance-uncovered, getUserQuota(t, userID))
		assert.Equal(t, tokenQuota-actualQuota, getTokenRemainQuota(t, userID))
		assert.Equal(t, int64(uncovered), billingFields(info)["subscription_wallet_charged"])
	})

	t.Run("a settlement whose subscription row is gone takes the whole difference from the balance", func(t *testing.T) {
		const userID, balance = 963, 10_000
		const difference = actualQuota - reservation
		truncate(t)
		seedUser(t, userID, balance)
		sub := seedPlan(t, userID, usedBefore, true, false)
		c, info := reserve(t, userID, "subscription_first", reservation)
		require.Equal(t, usedBefore+reservation, getSubscriptionUsed(t, sub.Id))
		require.Equal(t, balance, getUserQuota(t, userID))
		require.Equal(t, tokenQuota-reservation, getTokenRemainQuota(t, userID))
		removeSubscriptionRow(t, sub.Id)

		require.NoError(t, SettleBilling(c, info, actualQuota))
		assertOwedOnce := func(step string) {
			assert.Equal(t, difference, balance-getUserQuota(t, userID), step)
			assert.Equal(t, tokenQuota-actualQuota, getTokenRemainQuota(t, userID), step)
			fields := billingFields(info)
			assert.Equal(t, int64(difference), fields["subscription_wallet_charged"], step)
			assert.Equal(t, int64(difference), fields["wallet_quota_deducted"], step)
			assert.Equal(t, int64(reservation), fields["subscription_consumed"], step)
			assert.NotContains(t, fields, "subscription_post_delta", step)
		}
		assertOwedOnce("the settlement")

		require.NoError(t, info.Billing.Settle(actualQuota))
		assertOwedOnce("a second settlement")

		info.Billing.Refund(c)
		require.NoError(t, ShutdownAccounting(time.Minute))
		assertOwedOnce("a refund after the settlement")
	})

	t.Run("a settlement below the reservation whose subscription row is gone still fails", func(t *testing.T) {
		const userID, balance, reserved, actual = 964, 10_000, 300, 100
		truncate(t)
		seedUser(t, userID, balance)
		sub := seedPlan(t, userID, 100, true, false)
		c, info := reserve(t, userID, "subscription_first", reserved)
		removeSubscriptionRow(t, sub.Id)

		require.ErrorIs(t, SettleBilling(c, info, actual), gorm.ErrRecordNotFound)
		assert.Equal(t, balance, getUserQuota(t, userID))
		assert.Equal(t, tokenQuota-reserved, getTokenRemainQuota(t, userID))
		assert.NotContains(t, billingFields(info), "subscription_wallet_charged")
	})

	t.Run("a settlement whose subscription write fails for another reason is still an error", func(t *testing.T) {
		const userID, balance = 965, 10_000
		truncate(t)
		seedUser(t, userID, balance)
		sub := seedPlan(t, userID, usedBefore, true, false)
		c, info := reserve(t, userID, "subscription_first", reservation)

		failWritesOn(t, "user_subscriptions", sub.Id)
		err := SettleBilling(c, info, actualQuota)
		require.Error(t, err)
		require.NotErrorIs(t, err, gorm.ErrRecordNotFound)
		assert.Equal(t, usedBefore+reservation, getSubscriptionUsed(t, sub.Id), "the forced failure kept the subscription as it was")
		assert.Equal(t, balance, getUserQuota(t, userID))
		assert.Equal(t, tokenQuota-reservation, getTokenRemainQuota(t, userID))
		assert.NotContains(t, billingFields(info), "subscription_wallet_charged")
	})
}

// A task that completes above its reservation settles like a request: the
// subscription pays what it still holds and the balance pays the rest.
func TestRecalculateTaskQuotaAboveSubscriptionRemainder(t *testing.T) {
	setupSubscriptionSettleTables(t)
	ctx := context.Background()

	const (
		planTotal   = int64(1_000)
		preConsumed = 50
		actualQuota = 200
		balance     = 10_000
		tokenRemain = 5_000
	)
	cases := []struct {
		name        string
		id          int
		used        int64
		noEndDate   bool
		wantUsed    int64
		wantCharged int
		wantStatus  string
	}{
		{name: "a dated plan", id: 971, used: 950, wantUsed: 1_000, wantCharged: 100, wantStatus: "active"},
		{name: "a plan with no end date", id: 972, used: 950, noEndDate: true, wantUsed: 1_000, wantCharged: 100, wantStatus: "exhausted"},
		{name: "a difference the plan covers", id: 973, used: 500, wantUsed: 650, wantStatus: "active"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			truncate(t)
			seedUser(t, tc.id, balance)
			seedToken(t, tc.id, tc.id, fmt.Sprintf("sk-sub-task-%d", tc.id), tokenRemain)
			seedChannel(t, tc.id)
			sub := seedSubscriptionPlanAndInstance(t, tc.id, planTotal, tc.used, true, time.Hour)
			if tc.noEndDate {
				require.NoError(t, model.DB.Model(&model.SubscriptionPlan{}).Where("id = ?", sub.PlanId).Update("duration_unit", "none").Error)
				require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", sub.Id).Update("end_time", 0).Error)
			}
			seedChargedAccounting(t, tc.id, tc.id, tc.id, preConsumed, 1)
			task := makeTask(tc.id, tc.id, preConsumed, tc.id, BillingSourceSubscription, sub.Id)
			require.NoError(t, model.DB.Create(task).Error)

			RecalculateTaskQuota(ctx, task, actualQuota, common.NewMessage("task settled above its reservation"))

			var got model.UserSubscription
			require.NoError(t, model.DB.Where("id = ?", sub.Id).First(&got).Error)
			chargedToSubscription := got.AmountUsed - tc.used
			chargedToBalance := balance - getUserQuota(t, tc.id)
			assert.Equal(t, tc.wantUsed, got.AmountUsed)
			assert.Equal(t, tc.wantCharged, chargedToBalance)
			assert.Equal(t, int64(actualQuota-preConsumed), chargedToSubscription+int64(chargedToBalance), "every unit of the difference is charged to the subscription or to the balance")
			assert.Equal(t, tc.wantStatus, got.Status)
			assert.Equal(t, actualQuota, getTaskQuota(t, task.ID))
			assert.Equal(t, tokenRemain-(actualQuota-preConsumed), getTokenRemainQuota(t, tc.id))

			log := getLastLog(t)
			require.NotNil(t, log)
			assert.Equal(t, model.LogTypeConsume, log.Type)
			assert.Equal(t, actualQuota-preConsumed, log.Quota)
			var other map[string]any
			require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
			if tc.wantCharged == 0 {
				assert.NotContains(t, other, "subscription_wallet_charged")
				return
			}
			assert.EqualValues(t, tc.wantCharged, other["subscription_wallet_charged"])
		})
	}

	seedTask := func(t *testing.T, id int, taskQuota int) (*model.UserSubscription, *model.Task) {
		t.Helper()
		truncate(t)
		seedUser(t, id, balance)
		seedToken(t, id, id, fmt.Sprintf("sk-sub-task-%d", id), tokenRemain)
		seedChannel(t, id)
		sub := seedSubscriptionPlanAndInstance(t, id, planTotal, 500, true, time.Hour)
		seedChargedAccounting(t, id, id, id, taskQuota, 1)
		task := makeTask(id, id, taskQuota, id, BillingSourceSubscription, sub.Id)
		require.NoError(t, model.DB.Create(task).Error)
		return sub, task
	}
	assertNothingSettled := func(t *testing.T, id int, task *model.Task, taskQuota int) {
		t.Helper()
		assert.Equal(t, balance, getUserQuota(t, id))
		assert.Equal(t, tokenRemain, getTokenRemainQuota(t, id))
		assert.Equal(t, taskQuota, getTaskQuota(t, task.ID))
		assert.Nil(t, getLastLog(t))
	}

	t.Run("a task whose subscription row is gone takes the whole difference from the balance", func(t *testing.T) {
		const id, difference = 974, actualQuota - preConsumed
		sub, task := seedTask(t, id, preConsumed)
		require.Equal(t, int64(500), getSubscriptionUsed(t, sub.Id))
		removeSubscriptionRow(t, sub.Id)

		RecalculateTaskQuota(ctx, task, actualQuota, common.NewMessage("task settled above its reservation"))

		assert.Equal(t, difference, balance-getUserQuota(t, id))
		assert.Equal(t, tokenRemain-difference, getTokenRemainQuota(t, id))
		assert.Equal(t, actualQuota, getTaskQuota(t, task.ID))
		log := getLastLog(t)
		require.NotNil(t, log)
		assert.Equal(t, model.LogTypeConsume, log.Type)
		assert.Equal(t, difference, log.Quota)
		var other map[string]any
		require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
		assert.EqualValues(t, difference, other["subscription_wallet_charged"])
	})

	t.Run("a task below its reservation whose subscription row is gone settles nothing", func(t *testing.T) {
		const id, taskQuota = 975, 300
		sub, task := seedTask(t, id, taskQuota)
		removeSubscriptionRow(t, sub.Id)

		RecalculateTaskQuota(ctx, task, 100, common.NewMessage("task settled below its reservation"))

		assertNothingSettled(t, id, task, taskQuota)
	})

	t.Run("a task whose subscription write fails for another reason settles nothing", func(t *testing.T) {
		const id = 976
		sub, task := seedTask(t, id, preConsumed)
		failWritesOn(t, "user_subscriptions", sub.Id)

		RecalculateTaskQuota(ctx, task, actualQuota, common.NewMessage("task settled above its reservation"))

		assert.Equal(t, int64(500), getSubscriptionUsed(t, sub.Id), "the forced failure kept the subscription as it was")
		assertNothingSettled(t, id, task, preConsumed)
	})
}
