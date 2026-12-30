package service

import (
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// ---------------------------------------------------------------------------
// FundingSource — 资金来源接口（钱包 or 订阅）
// ---------------------------------------------------------------------------

// FundingSource 抽象了预扣费的资金来源。
type FundingSource interface {
	// Source 返回资金来源标识："wallet" 或 "subscription"
	Source() string
	// PreConsume 从该资金来源预扣 amount 额度
	PreConsume(amount int) error
	// Settle 根据差额调整资金来源（正数补扣，负数退还）
	Settle(delta int) error
	// Refund 退还所有预扣费
	Refund() error
}

// ---------------------------------------------------------------------------
// WalletFunding — 钱包资金来源实现
// ---------------------------------------------------------------------------

// ErrInsufficientWalletQuota 钱包原子预扣失败（余额不足），未发生任何扣减。
// BillingSession 据此映射为 ErrorCodeInsufficientUserQuota，
// 使 wallet_first 等计费偏好可以回退到订阅。
var ErrInsufficientWalletQuota = errors.New("wallet quota insufficient")

type WalletFunding struct {
	userId   int
	consumed int // 实际预扣的用户额度
}

func (w *WalletFunding) Source() string { return BillingSourceWallet }

func (w *WalletFunding) PreConsume(amount int) error {
	if amount <= 0 {
		return nil
	}
	reserved, err := model.TryReserveUserQuota(w.userId, amount)
	if err != nil {
		return err
	}
	if !reserved {
		return ErrInsufficientWalletQuota
	}
	// 发送前补扣会再次预扣，累加后退款才能退回全部预扣。
	w.consumed += amount
	return nil
}

func (w *WalletFunding) Settle(delta int) error {
	if delta == 0 {
		return nil
	}
	if delta > 0 {
		return model.DecreaseUserQuota(w.userId, delta, false)
	}
	return model.IncreaseUserQuota(w.userId, -delta, false)
}

func (w *WalletFunding) Refund() error {
	if w.consumed <= 0 {
		return nil
	}
	// IncreaseUserQuota 是 quota += N 的非幂等操作，不能重试，否则会多退额度。
	// 订阅的 RefundSubscriptionPreConsume 有 requestId 幂等保护所以可以重试。
	return model.IncreaseUserQuota(w.userId, w.consumed, false)
}

// ---------------------------------------------------------------------------
// SubscriptionFunding — 订阅资金来源实现
// ---------------------------------------------------------------------------

type SubscriptionFunding struct {
	requestId      string
	userId         int
	modelName      string
	amount         int64 // 预扣的订阅额度（subConsume）
	subscriptionId int
	preConsumed    int64
	settledDelta   int64
	// endsWhenSpent: the subscription has no end date and ends at the settlement
	// that leaves no unit on it. remainderReturned: the reservation was refused
	// after it ended such a subscription and its remainder went to the balance.
	endsWhenSpent     bool
	remainderReturned bool
	// 以下字段在 PreConsume 成功后填充，供 RelayInfo 同步使用
	AmountTotal     int64
	AmountUsedAfter int64
	PlanId          int
	PlanTitle       string
}

func (s *SubscriptionFunding) Source() string { return BillingSourceSubscription }

func (s *SubscriptionFunding) PreConsume(_ int) error {
	// amount 参数被忽略，使用内部 s.amount（已在构造时根据 preConsumedQuota 计算）
	res, err := model.PreConsumeUserSubscription(s.requestId, s.userId, s.modelName, 0, s.amount)
	if err != nil {
		s.remainderReturned = errors.Is(err, model.ErrSubscriptionRemainderReturned)
		return err
	}
	s.subscriptionId = res.UserSubscriptionId
	s.endsWhenSpent = res.NoEndDate
	s.preConsumed = res.PreConsumed
	s.AmountTotal = res.AmountTotal
	s.AmountUsedAfter = res.AmountUsedAfter
	// 获取订阅计划信息
	if planInfo, err := model.GetSubscriptionPlanInfoByUserSubscriptionId(res.UserSubscriptionId); err == nil && planInfo != nil {
		s.PlanId = planInfo.PlanId
		s.PlanTitle = planInfo.PlanTitle
	}
	return nil
}

func (s *SubscriptionFunding) Settle(delta int) error {
	// An exact reservation still ends a subscription with no end date once its
	// last unit is spent.
	if delta == 0 && !s.endsWhenSpent {
		s.settledDelta = 0
		return nil
	}
	applied, err := settleSubscriptionDelta(s.userId, s.subscriptionId, delta)
	if err != nil {
		return err
	}
	s.settledDelta = applied
	return nil
}

// settleSubscriptionDelta applies a settlement delta to a subscription and
// returns what the subscription applied. A subscription whose row no longer
// exists applies nothing of a positive delta, which is then owed from the
// balance like any part a subscription does not cover. Every other error, and
// a missing row on a delta that is not positive, is returned.
func settleSubscriptionDelta(userId int, subscriptionId int, delta int) (int64, error) {
	applied, err := model.SettleUserSubscriptionDelta(subscriptionId, int64(delta))
	if delta > 0 && errors.Is(err, gorm.ErrRecordNotFound) {
		common.SysLog(common.LogText("subscription %d no longer exists at settlement, the whole delta of %d is owed from the balance of user %d",
			subscriptionId, delta, userId))
		return 0, nil
	}
	return applied, err
}

// chargeWalletForUncoveredSettlement takes from the user's balance the part of a
// positive settlement delta that the subscription did not apply, and returns
// the units taken. The work is done and its cost is owed whatever the account's
// billing preference is, so the balance may go below zero, as it may at the
// settlement of a wallet request. The caller makes sure it runs once for a
// settlement.
func chargeWalletForUncoveredSettlement(userId int, subscriptionId int, delta int, applied int64) (int, error) {
	if delta <= 0 || applied >= int64(delta) {
		return 0, nil
	}
	// A subscription never gives units back on a positive delta, so the
	// uncovered part is at most the delta itself.
	uncovered := int(min(int64(delta)-applied, int64(delta)))
	if err := model.DecreaseUserQuota(userId, uncovered, false); err != nil {
		return 0, fmt.Errorf("subscription %d covered %d of a settlement delta of %d, charging the rest to the balance of user %d failed: %w",
			subscriptionId, applied, delta, userId, err)
	}
	common.SysLog(common.LogText("subscription %d covered %d of a settlement delta of %d, %d quota charged to the balance of user %d",
		subscriptionId, applied, delta, uncovered, userId))
	return uncovered, nil
}

func (s *SubscriptionFunding) Refund() error {
	if s.preConsumed <= 0 {
		return nil
	}
	return refundWithRetry(func() error {
		return model.RefundSubscriptionPreConsume(s.requestId)
	})
}

// refundWithRetry 尝试多次执行退款操作以提高成功率，只能用于基于事务的退款函数！！！！！！
// try to refund with retries, only for refund functions based on transactions!!!
func refundWithRetry(fn func() error) error {
	if fn == nil {
		return nil
	}
	const maxAttempts = 3
	var lastErr error
	for i := range maxAttempts {
		if err := fn(); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if i < maxAttempts-1 {
			time.Sleep(time.Duration(200*(i+1)) * time.Millisecond)
		}
	}
	return lastErr
}
