package admin

import (
	"fmt"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
)

var actionLabels = map[string]string{
	audit.ActionPasswordChanged:            "Password changed",
	audit.ActionPasswordReset:              "Password reset",
	audit.ActionRefreshReuseDetected:       "Reused sign-in token detected; sessions revoked",
	audit.ActionLoginLocked:                "Sign-in locked after failed attempts",
	audit.ActionInvitationAccepted:         "Invitation accepted",
	audit.ActionSuperAdminCreated:          "Super admin account created",
	audit.ActionShopCreated:                "Shop created",
	audit.ActionShopUpdated:                "Shop details updated",
	audit.ActionShopSuspended:              "Shop suspended",
	audit.ActionShopActivated:              "Shop reactivated",
	audit.ActionShopOwnerInviteResent:      "Owner invitation sent again",
	audit.ActionShopProfileUpdated:         "Shop profile updated",
	audit.ActionShopTaxSettingsUpdated:     "Tax settings updated",
	audit.ActionShopInvoiceSettingsUpdated: "Invoice settings updated",
	audit.ActionShopMarketplaceUpdated:     "Marketplace settings updated",
	audit.ActionShopPaymentSettingsUpdated: "Payment settings updated",
	audit.ActionShopPaymentQRUpdated:       "Payment QR image uploaded",
	audit.ActionShopPaymentQRRemoved:       "Payment QR image removed",
	audit.ActionStaffInvited:               "Employee invited",
	audit.ActionStaffPermissionsUpdated:    "Employee permissions changed",
	audit.ActionStaffDisabled:              "Employee disabled",
	audit.ActionStaffEnabled:               "Employee enabled",
	audit.ActionStaffInviteResent:          "Employee invitation sent again",
	audit.ActionPlatformSettingsUpdated:    "Platform settings updated",
	audit.ActionProductPriceChanged:        "Product price changed",
	audit.ActionProductDeactivated:         "Product deactivated",
	audit.ActionProductActivated:           "Product activated",
	audit.ActionInventoryStockIn:           "Stock received",
	audit.ActionInventoryAdjusted:          "Stock adjusted",
	audit.ActionOrderPlaced:                "Online order placed",
	audit.ActionOrderAccepted:              "Online order accepted",
	audit.ActionOrderPreparing:             "Online order being prepared",
	audit.ActionOrderReady:                 "Online order ready",
	audit.ActionOrderCompleted:             "Online order completed",
	audit.ActionOrderRejected:              "Online order rejected",
	audit.ActionOrderCancelled:             "Online order cancelled",
	audit.ActionOrderExpired:               "Online order expired",
	audit.ActionOrderBillCreated:           "Bill created for online order",
	audit.ActionOrderPaymentReferenceAdded: "Payment reference added to online order",
	audit.ActionOrderPaymentConfirmed:      "Online order payment confirmed",
	audit.ActionOrderPaymentNotReceived:    "Online order payment marked not received",
}

// Describe turns an audit entry into a one-line, human-readable summary.
// Unknown actions fall back to the action name.
func Describe(action string, summary bson.M) string {
	label, ok := actionLabels[action]
	if !ok {
		return action
	}
	switch action {
	case audit.ActionShopSuspended:
		if r, ok := summary["reason"].(string); ok && r != "" {
			return label + ": " + r
		}
	case audit.ActionInvitationAccepted:
		if r, ok := summary["role"].(string); ok && r != "" {
			return fmt.Sprintf("%s (%s)", label, r)
		}
	case audit.ActionShopCreated:
		if n, ok := summary["name"].(string); ok && n != "" {
			return label + ": " + n
		}
	}
	if strings.HasPrefix(action, "order.") {
		if n, ok := summary["orderNumber"].(string); ok && n != "" {
			label += " " + n
		}
		if r, ok := summary["reason"].(string); ok && r != "" {
			return label + ": " + r
		}
		return label
	}
	if changed := stringList(summary["changed"]); len(changed) > 0 {
		return label + " (" + strings.Join(changed, ", ") + ")"
	}
	return label
}

func stringList(v any) []string {
	var out []string
	switch l := v.(type) {
	case []string:
		out = l
	case bson.A:
		for _, x := range l {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	case []any:
		for _, x := range l {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

// plainDetails converts decoded BSON values (bson.D, bson.A, ObjectIDs)
// into JSON-friendly maps, slices and strings.
func plainDetails(m bson.M) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = plain(v)
	}
	return out
}

func plain(v any) any {
	switch x := v.(type) {
	case bson.D:
		m := make(map[string]any, len(x))
		for _, e := range x {
			m[e.Key] = plain(e.Value)
		}
		return m
	case bson.M:
		return plainDetails(x)
	case map[string]any:
		return plainDetails(bson.M(x))
	case bson.A:
		l := make([]any, 0, len(x))
		for _, e := range x {
			l = append(l, plain(e))
		}
		return l
	case []any:
		return plain(bson.A(x))
	case bson.ObjectID:
		return x.Hex()
	case bson.DateTime:
		return x.Time().UTC()
	}
	return v
}
