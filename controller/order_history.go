package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
)

// orderHistoryItem is an order with what its row does not hold: the title of
// the plan it is for, the name of its payment method on the purchase page, and
// what the payment provider has on record about it.
type orderHistoryItem struct {
	*model.TopUp
	PlanTitle         string                `json:"plan_title,omitempty"`
	PaymentMethodName string                `json:"payment_method_name,omitempty"`
	Payment           *service.OrderPayment `json:"payment,omitempty"`
}

type orderHistoryPage struct {
	*common.PageInfo
	// PaymentsUnavailable says that the payment provider did not answer, so
	// the orders are listed without their payments.
	PaymentsUnavailable bool `json:"payments_unavailable,omitempty"`
}

// newOrderHistoryPage completes one page of orders. The payment provider is
// asked only about the orders on it, so a buyer's page holds nothing about
// another buyer's payment.
func newOrderHistoryPage(c *gin.Context, pageInfo *common.PageInfo, topups []*model.TopUp) orderHistoryPage {
	page := orderHistoryPage{PageInfo: pageInfo}
	items := make([]*orderHistoryItem, 0, len(topups))
	tradeNos := make([]string, 0, len(topups))
	for _, topup := range topups {
		items = append(items, &orderHistoryItem{TopUp: topup, PaymentMethodName: operation_setting.PayMethodName(topup.PaymentMethod)})
		tradeNos = append(tradeNos, topup.TradeNo)
	}
	pageInfo.SetItems(items)

	planOrders, err := model.GetSubscriptionOrderSummaries(tradeNos)
	if err != nil {
		common.SysError(common.LogText("failed to read the plan orders of an order history page: %s", err.Error()))
	}
	epayItems := make([]*orderHistoryItem, 0, len(items))
	epayOrders := make([]string, 0, len(items))
	for _, item := range items {
		provider := item.PaymentProvider
		if planOrder, found := planOrders[item.TradeNo]; found {
			item.PlanTitle = planOrder.PlanTitle
			provider = planOrder.PaymentProvider
		}
		if provider == model.PaymentProviderEpay {
			epayItems = append(epayItems, item)
			epayOrders = append(epayOrders, item.TradeNo)
		}
	}

	address := operation_setting.GetOrderPaymentLookupURL()
	if address == "" || len(epayOrders) == 0 {
		return page
	}
	payments, err := service.LookupOrderPayments(c.Request.Context(), address, epayOrders)
	if err != nil {
		common.SysError(common.LogText("order payment lookup failed: %s", err.Error()))
		page.PaymentsUnavailable = true
		return page
	}
	for _, item := range epayItems {
		payment, found := payments[item.TradeNo]
		if found && service.IsKnownOrderPaymentState(payment.State) {
			item.Payment = &payment
		} else if !found && item.Status == common.TopUpStatusPending {
			// The buyer never reached the provider with this order.
			item.Payment = &service.OrderPayment{State: service.OrderPaymentUnpaid}
		}
	}
	return page
}
