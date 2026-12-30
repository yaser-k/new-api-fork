package controller

import (
	"maps"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
)

func filterPricingByUsableGroups(pricing []model.Pricing, usableGroup map[string]string) []model.Pricing {
	if len(pricing) == 0 {
		return pricing
	}
	if len(usableGroup) == 0 {
		return []model.Pricing{}
	}

	filtered := make([]model.Pricing, 0, len(pricing))
	for _, item := range pricing {
		// The pricing cache is shared by all viewers.
		groups := make([]string, 0, len(item.EnableGroup))
		for _, group := range item.EnableGroup {
			if _, ok := usableGroup[group]; ok || group == "all" {
				groups = append(groups, group)
			}
		}
		if len(groups) > 0 {
			item.EnableGroup = groups
			filtered = append(filtered, item)
		}
	}
	return filtered
}

// pricingVisibleGroups returns the groups whose models and ratios the pricing
// page lists. By default these are the groups the viewer may use. With
// showAll, every group that has a group ratio and is not hidden is added,
// named by itself; a hidden group the viewer may use stays listed.
// It only widens what is displayed: which groups a user may use is still
// decided by service.GetUserUsableGroups.
func pricingVisibleGroups(usableGroup map[string]string, groupRatio map[string]float64, showAll bool, hiddenGroups []string) map[string]string {
	visible := make(map[string]string, len(usableGroup)+len(groupRatio))
	maps.Copy(visible, usableGroup)
	if !showAll {
		return visible
	}
	for group := range groupRatio {
		if _, ok := visible[group]; ok || slices.Contains(hiddenGroups, group) {
			continue
		}
		visible[group] = group
	}
	return visible
}

func GetPricing(c *gin.Context) {
	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	ownGroup := service.GetUserUsableGroups(userGroup)
	// The groups the viewer may use, before every group is listed, so the
	// pricing page can head each model with a price the viewer can pay.
	ownGroups := slices.AppendSeq(make([]string, 0, len(ownGroup)), maps.Keys(ownGroup))
	slices.Sort(ownGroups)
	usableGroup := pricingVisibleGroups(ownGroup, ratio_setting.GetGroupRatioCopy(),
		operation_setting.IsPricingShowAllGroups(), operation_setting.GetPricingHiddenGroups())
	retirements := operation_setting.GetModelRetirementsCopy()
	// Only administrators see the billing expressions behind public prices,
	// and the ratios behind every price.
	isAdmin := c.GetInt("role") >= common.RoleAdminUser
	pricing := model.GetPublicPricing()
	if isAdmin {
		pricing = model.GetPricing()
	}
	pricing = filterPricingByUsableGroups(withoutRetiredPricing(pricing, retirements), usableGroup)
	if !isAdmin {
		// A channel may list a price row of a model's key (<model>#<key>);
		// it is no model a customer can choose.
		models := make([]model.Pricing, 0, len(pricing))
		for _, item := range pricing {
			if !ratio_setting.IsModelPriceKey(item.ModelName) {
				models = append(models, item)
			}
		}
		pricing = models
	}
	groupRatio := ratio_setting.GetGroupRatioCopy()
	for group := range groupRatio {
		if _, ok := usableGroup[group]; !ok {
			delete(groupRatio, group)
			continue
		}
		if userGroup != "" {
			if ratio, ok := ratio_setting.GetGroupGroupRatio(userGroup, group); ok {
				groupRatio[group] = ratio
			}
		}
	}

	// The group the viewer's requests are made in unless another is picked: a
	// visitor's is the one a new account is created in. Named only when it is
	// listed, so a hidden group's name stays hidden.
	viewerGroup := userGroup
	if viewerGroup == "" {
		viewerGroup = model.NewUserGroup
	}
	if _, ok := usableGroup[viewerGroup]; !ok {
		viewerGroup = ""
	}

	// Labels and notes only for the listed groups, so a hidden group's name
	// stays hidden.
	groupLabels := make(map[string]map[string]string)
	for group, labels := range operation_setting.GetPricingGroupLabels() {
		if _, ok := usableGroup[group]; ok {
			groupLabels[group] = labels
		}
	}
	groupNotes := make(map[string]map[string]string)
	for group, notes := range operation_setting.GetPricingGroupNotes() {
		if _, ok := usableGroup[group]; ok {
			groupNotes[group] = notes
		}
	}

	response := gin.H{
		"success":            true,
		"data":               pricing,
		"vendors":            model.GetVendors(),
		"usable_group":       usableGroup,
		"own_groups":         ownGroups,
		"viewer_group":       viewerGroup,
		"group_labels":       groupLabels,
		"group_notes":        groupNotes,
		"supported_endpoint": model.GetSupportedEndpointMap(),
		"auto_groups":        service.GetUserAutoGroup(userGroup),
		"model_order":        service.BuildModelSquareOrder(pricing),
		"pricing_version":    "a42d372ccf0b5dd13ecf71203521f9d2",
	}
	if isAdmin {
		response["group_ratio"] = groupRatio
	} else {
		// Everyone else gets each listed group's prices, computed for this
		// viewer: never the ratios, price levels or expressions behind them.
		response["data"] = model.GroupPricingFor(pricing, groupRatio, ownGroups, viewerGroup, time.Now())
	}
	if retiredModels := pricingRetiredModels(retirements); len(retiredModels) > 0 {
		response["retired_models"] = retiredModels
	}
	c.JSON(200, response)
}

type pricingRetiredModel struct {
	ModelName string `json:"model_name"`
	RetiredAt string `json:"retired_at"`
	Successor string `json:"successor"`
	NoticeURL string `json:"notice_url,omitempty"`
	Note      string `json:"note,omitempty"`
}

// pricingRetiredModels lists the retired models for the pricing page, newest
// retirement first, then by name.
func pricingRetiredModels(retirements map[string]operation_setting.ModelRetirement) []pricingRetiredModel {
	retiredModels := make([]pricingRetiredModel, 0, len(retirements))
	for name, retirement := range retirements {
		retiredModels = append(retiredModels, pricingRetiredModel{
			ModelName: name,
			RetiredAt: retirement.RetiredAt,
			Successor: retirement.Successor,
			NoticeURL: retirement.NoticeURL,
			Note:      retirement.Note,
		})
	}
	sort.Slice(retiredModels, func(i, j int) bool {
		if retiredModels[i].RetiredAt != retiredModels[j].RetiredAt {
			return retiredModels[i].RetiredAt > retiredModels[j].RetiredAt
		}
		return retiredModels[i].ModelName < retiredModels[j].ModelName
	})
	return retiredModels
}

// reportedRetiredPricing holds the retired models already reported as still
// priced, so each is logged once per process.
var reportedRetiredPricing sync.Map

// withoutRetiredPricing drops retired models from the live pricing: they are
// listed in retired_models instead. A retired model that is still priced is a
// misconfiguration, reported once in the server log.
func withoutRetiredPricing(pricing []model.Pricing, retirements map[string]operation_setting.ModelRetirement) []model.Pricing {
	if len(retirements) == 0 {
		return pricing
	}
	live := make([]model.Pricing, 0, len(pricing))
	for _, item := range pricing {
		if _, retired := retirements[item.ModelName]; !retired {
			live = append(live, item)
			continue
		}
		if _, reported := reportedRetiredPricing.LoadOrStore(item.ModelName, struct{}{}); !reported {
			common.SysLog(common.LogText("retired model %q still has live pricing; the pricing page shows it as retired", item.ModelName))
		}
	}
	return live
}

type modelSquareUsage struct {
	ModelName  string `json:"model_name"`
	Icon       string `json:"icon,omitempty"`
	VendorName string `json:"vendor_name,omitempty"`
	VendorIcon string `json:"vendor_icon,omitempty"`
	Requests   int64  `json:"requests"`
	Tokens     int64  `json:"tokens"`
}

// GetModelSquareUsage lists every model of the model square, whichever group
// can see it, with its usage for the order preview.
func GetModelSquareUsage(c *gin.Context) {
	days := c.DefaultQuery("days", "7")
	if err := operation_setting.ValidateModelSquareOption("model_square_setting.sort_days", days); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, err)
		return
	}
	dayCount, _ := strconv.Atoi(days)
	totals, err := service.GetModelUsageTotals(dayCount)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	usage := make(map[string]model.ModelUsageTotal, len(totals))
	for _, total := range totals {
		usage[total.ModelName] = total
	}
	// A retired model is not on the model square, so it has no place to order.
	pricing := withoutRetiredPricing(model.GetPricing(), operation_setting.GetModelRetirementsCopy())
	vendors := make(map[int]model.PricingVendor)
	for _, vendor := range model.GetVendors() {
		vendors[vendor.ID] = vendor
	}
	rows := make([]modelSquareUsage, 0, len(pricing))
	for _, item := range pricing {
		vendor := vendors[item.VendorID]
		total := usage[item.ModelName]
		rows = append(rows, modelSquareUsage{
			ModelName:  item.ModelName,
			Icon:       item.Icon,
			VendorName: vendor.Name,
			VendorIcon: vendor.Icon,
			Requests:   total.Requests,
			Tokens:     total.Tokens,
		})
	}
	common.ApiSuccess(c, rows)
}

func ResetModelRatio(c *gin.Context) {
	defaultStr := ratio_setting.DefaultModelRatio2JSONString()
	err := model.UpdateOption("ModelRatio", defaultStr)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	err = ratio_setting.UpdateModelRatioByJSONString(defaultStr)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccessT(c, "Model ratios reset", nil)
}
