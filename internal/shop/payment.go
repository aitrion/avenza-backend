package shop

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/validation"
)

// Payment field limits.
const maxUPINameLen = 100

// UpdatePayment changes the shop's direct-payment options. Enabling a
// mode needs its details: UPI needs a UPI ID or a QR image, bank transfer
// needs bank details. Audited (field names only, never account numbers).
func (s *Service) UpdatePayment(ctx context.Context, actor audit.Actor, shopID bson.ObjectID, p PaymentPatch) (View, error) {
	before, after, err := s.mutate(ctx, shopID, func(next *Shop) error {
		verr := &validation.Error{}
		pay := &next.Settings.Payment
		if p.AcceptCash != nil {
			pay.AcceptCash = *p.AcceptCash
		}
		if p.AcceptUPI != nil {
			pay.AcceptUPI = *p.AcceptUPI
		}
		if p.AcceptBankTransfer != nil {
			pay.AcceptBankTransfer = *p.AcceptBankTransfer
		}
		if p.UPIID.Set {
			id := strings.TrimSpace(p.UPIID.Value)
			if id != "" && !ValidUPIID(id) {
				verr.Add("upiId", "upi", "Enter a valid UPI ID, for example shopname@okaxis.")
			}
			pay.UPIID = id
		}
		if p.UPIName.Set {
			pay.UPIName = optionalText(verr, "upiName", p.UPIName.Value, maxUPINameLen)
		}
		if p.Bank.Set {
			if p.Bank.Null {
				pay.Bank = nil
			} else {
				pay.Bank = bankAccount(verr, p.Bank.Value)
			}
		}
		checkPaymentModes(verr, *pay)
		return verr.OrNil()
	})
	if err != nil {
		return View{}, err
	}
	s.record(ctx, actor, audit.ActionShopPaymentSettingsUpdated, after.ID, paymentAuditSummary(before, after))
	return s.render(ctx, after)
}

func bankAccount(verr *validation.Error, in BankInput) *BankAccount {
	b := &BankAccount{
		AccountName:   requiredText(verr, "bank.accountName", in.AccountName, 2, maxBankTextLen),
		AccountNumber: strings.ReplaceAll(strings.TrimSpace(in.AccountNumber), " ", ""),
		IFSC:          strings.ToUpper(strings.TrimSpace(in.IFSC)),
		BankName:      requiredText(verr, "bank.bankName", in.BankName, 2, maxBankTextLen),
		Branch:        optionalText(verr, "bank.branch", in.Branch, maxBankTextLen),
	}
	switch {
	case b.AccountNumber == "":
		verr.Add("bank.accountNumber", "required", "This field is required.")
	case !ValidAccountNumber(b.AccountNumber):
		verr.Add("bank.accountNumber", "account_number", "Must be 9 to 18 digits.")
	}
	switch {
	case b.IFSC == "":
		verr.Add("bank.ifsc", "required", "This field is required.")
	case !ValidIFSC(b.IFSC):
		verr.Add("bank.ifsc", "ifsc", "Enter a valid 11-character IFSC, for example SBIN0001234.")
	}
	return b
}

// checkPaymentModes enforces "an enabled mode has its details".
func checkPaymentModes(verr *validation.Error, p PaymentSettings) {
	if p.AcceptUPI && p.UPIID == "" && !p.HasQRImage && !hasField(verr, "upiId") {
		verr.Add("acceptUpi", "upi_details_required", "Add a UPI ID or upload a QR image before accepting UPI.")
	}
	if p.AcceptBankTransfer && p.Bank == nil && !hasFieldPrefix(verr, "bank.") {
		verr.Add("acceptBankTransfer", "bank_details_required", "Add bank account details before accepting bank transfers.")
	}
}

func hasFieldPrefix(verr *validation.Error, prefix string) bool {
	for _, f := range verr.Fields {
		if strings.HasPrefix(f.Field, prefix) {
			return true
		}
	}
	return false
}

// paymentAuditSummary lists what changed. Account numbers are masked.
func paymentAuditSummary(before, after Shop) bson.M {
	m := bson.M{
		"changed":            changedFields(before, after),
		"acceptCash":         after.Settings.Payment.AcceptCash,
		"acceptUpi":          after.Settings.Payment.AcceptUPI,
		"acceptBankTransfer": after.Settings.Payment.AcceptBankTransfer,
	}
	if b := after.Settings.Payment.Bank; b != nil {
		m["bankAccountLast4"] = last4(b.AccountNumber)
	}
	return m
}

func last4(s string) string {
	if len(s) <= 4 {
		return s
	}
	return s[len(s)-4:]
}

// QRUpload is PUT /shops/{shopId}/settings/payment/qr.
type QRUpload struct {
	ContentType string `json:"contentType"`
	DataBase64  string `json:"dataBase64"`
}

// decodeQR validates an upload: allowed type, valid base64, at most
// MaxQRImageBytes, and magic bytes matching the declared type.
func decodeQR(in QRUpload) ([]byte, error) {
	ct := strings.ToLower(strings.TrimSpace(in.ContentType))
	switch ct {
	case ContentTypePNG, ContentTypeJPEG, ContentTypeWebP:
	case "":
		return nil, validation.Field("contentType", "required", "This field is required.")
	default:
		return nil, validation.Field("contentType", "oneof", "Must be one of: image/png, image/jpeg, image/webp.")
	}
	raw := strings.Join(strings.Fields(in.DataBase64), "")
	if raw == "" {
		return nil, validation.Field("dataBase64", "required", "This field is required.")
	}
	// Reject before decoding when the encoded text alone is clearly too big.
	if base64.StdEncoding.DecodedLen(len(raw)) > MaxQRImageBytes+3 {
		return nil, validation.Field("dataBase64", "max_size", "The image must be 300 KB or smaller.")
	}
	data, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, validation.Field("dataBase64", "base64", "Must be standard base64 data.")
	}
	if len(data) > MaxQRImageBytes {
		return nil, validation.Field("dataBase64", "max_size", "The image must be 300 KB or smaller.")
	}
	if !ImageMatches(ct, data) {
		return nil, validation.Field("dataBase64", "content_type", "The file is not a valid "+ct+" image.")
	}
	return data, nil
}

// SetPaymentQR stores the shop's UPI QR image (replacing any previous one).
func (s *Service) SetPaymentQR(ctx context.Context, actor audit.Actor, shopID bson.ObjectID, in QRUpload) (View, error) {
	data, err := decodeQR(in)
	if err != nil {
		return View{}, err
	}
	if _, err := s.repo.FindByID(ctx, shopID); err != nil {
		return View{}, err
	}
	// Store the image first, then publish it by setting the flag.
	if err := s.assets.Put(ctx, Asset{
		ShopID: shopID, Kind: AssetKindPaymentQR, ContentType: strings.ToLower(strings.TrimSpace(in.ContentType)),
		Data: data, SizeBytes: len(data), UpdatedBy: actor.UserID, UpdatedAt: s.now(),
	}); err != nil {
		return View{}, err
	}
	_, after, err := s.mutate(ctx, shopID, func(next *Shop) error {
		next.Settings.Payment.HasQRImage = true
		return nil
	})
	if err != nil {
		return View{}, err
	}
	s.record(ctx, actor, audit.ActionShopPaymentQRUpdated, shopID, bson.M{"sizeBytes": len(data), "contentType": in.ContentType})
	return s.render(ctx, after)
}

// DeletePaymentQR removes the QR image. UPI must be off, or have a UPI ID.
func (s *Service) DeletePaymentQR(ctx context.Context, actor audit.Actor, shopID bson.ObjectID) (View, error) {
	_, after, err := s.mutate(ctx, shopID, func(next *Shop) error {
		next.Settings.Payment.HasQRImage = false
		verr := &validation.Error{}
		checkPaymentModes(verr, next.Settings.Payment)
		if len(verr.Fields) > 0 {
			return validation.Field("acceptUpi", "upi_details_required", "Turn off UPI or add a UPI ID before removing the QR image.")
		}
		return nil
	})
	if err != nil {
		return View{}, err
	}
	// Unpublish first, then delete the bytes.
	if err := s.assets.Delete(ctx, shopID, AssetKindPaymentQR); err != nil {
		return View{}, err
	}
	s.record(ctx, actor, audit.ActionShopPaymentQRRemoved, shopID, nil)
	return s.render(ctx, after)
}

// PaymentQR returns the shop's QR image for its own staff (shop.view).
// ErrAssetNotFound if there is none.
func (s *Service) PaymentQR(ctx context.Context, shopID bson.ObjectID) (Asset, error) {
	sh, err := s.repo.FindByID(ctx, shopID)
	if err != nil {
		return Asset{}, err
	}
	if !sh.Settings.Payment.HasQRImage {
		return Asset{}, ErrAssetNotFound
	}
	return s.assets.Get(ctx, shopID, AssetKindPaymentQR)
}

// PublicPaymentQR returns the QR image only when the shop is on the
// marketplace (platform marketplace on, shop accessible and visible).
// ErrNotFound otherwise, so hidden shops are indistinguishable from
// unknown ones.
func (s *Service) PublicPaymentQR(ctx context.Context, shopID bson.ObjectID) (Asset, error) {
	sh, err := s.repo.FindByID(ctx, shopID)
	if err != nil {
		return Asset{}, err
	}
	enabled, err := s.platform.MarketplaceEnabled(ctx)
	if err != nil {
		return Asset{}, err
	}
	if !enabled || !sh.Marketplace.Visible || Evaluate(sh, Today(s.now())).Access != AccessOK || !sh.Settings.Payment.HasQRImage {
		return Asset{}, ErrNotFound
	}
	a, err := s.assets.Get(ctx, shopID, AssetKindPaymentQR)
	if errors.Is(err, ErrAssetNotFound) {
		return Asset{}, ErrNotFound
	}
	return a, err
}
