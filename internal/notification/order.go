package notification

import (
	"bytes"
	"context"
	"fmt"
	htmltemplate "html/template"
	"strings"
	texttemplate "text/template"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/mailer"
)

// OrderEvent is what an order email is about.
type OrderEvent string

// Order emails. Placed goes to the shop owner; the others to the customer.
const (
	OrderPlaced             OrderEvent = "placed"
	OrderAccepted           OrderEvent = "accepted"
	OrderReady              OrderEvent = "ready"
	OrderRejected           OrderEvent = "rejected"
	OrderCancelled          OrderEvent = "cancelled"
	OrderExpired            OrderEvent = "expired"
	OrderPaymentNotReceived OrderEvent = "payment_not_received"
)

// OrderEmail is the data for an order email. It never carries bank
// account numbers or payment references.
type OrderEmail struct {
	To              string
	Name            string // recipient's name
	ShopName        string
	OrderNumber     string
	CustomerName    string // for the shop owner
	GrandTotalPaise int64
	ItemCount       int
	Fulfilment      string // pickup | delivery
	PaymentMode     string // cash | upi | bank_transfer
	Note            string // reason or note from the shop or customer
	// Path is the web route of the order (joined to the web origin).
	Path string
}

type orderData struct {
	Name      string
	Headline  string
	Message   string
	NoteLabel string
	Note      string
	Details   [][2]string
	Link      string
	LinkLabel string
}

// Rupees formats paise as "₹1,234.50".
func Rupees(paise int64) string {
	neg := paise < 0
	if neg {
		paise = -paise
	}
	whole, frac := paise/100, paise%100
	s := fmt.Sprintf("%d", whole)
	// Indian grouping: last three digits, then pairs (12,34,567).
	if len(s) > 3 {
		head, tail := s[:len(s)-3], s[len(s)-3:]
		var parts []string
		for len(head) > 2 {
			parts = append([]string{head[len(head)-2:]}, parts...)
			head = head[:len(head)-2]
		}
		if head != "" {
			parts = append([]string{head}, parts...)
		}
		s = strings.Join(parts, ",") + "," + tail
	}
	out := fmt.Sprintf("₹%s.%02d", s, frac)
	if neg {
		out = "-" + out
	}
	return out
}

func modeLabel(m string) string {
	switch m {
	case "upi":
		return "UPI"
	case "bank_transfer":
		return "Bank transfer"
	case "cash":
		return "Cash"
	}
	return m
}

func fulfilmentLabel(f string) string {
	if f == "delivery" {
		return "Delivery"
	}
	return "Pickup at the shop"
}

// SendOrder emails an order update.
func (e *Emailer) SendOrder(ctx context.Context, ev OrderEvent, m OrderEmail) error {
	d := orderData{
		Name: m.Name, Note: m.Note, Link: e.webOrigin + m.Path, LinkLabel: "View order",
		Details: [][2]string{
			{"Order", m.OrderNumber}, {"Shop", m.ShopName}, {"Total", Rupees(m.GrandTotalPaise)},
			{"Items", fmt.Sprintf("%d", m.ItemCount)}, {"Fulfilment", fulfilmentLabel(m.Fulfilment)}, {"Payment", modeLabel(m.PaymentMode)},
		},
	}
	var subject string
	switch ev {
	case OrderPlaced:
		subject = "New order " + m.OrderNumber + " from " + m.CustomerName
		d.Headline = "You have a new online order."
		d.Message = m.CustomerName + " placed order " + m.OrderNumber + ". Accept or reject it within 24 hours; after that it expires and the reserved stock is released."
		d.Details = append([][2]string{{"Customer", m.CustomerName}}, d.Details...)
		d.NoteLabel, d.LinkLabel = "Customer's note", "Open the order queue"
	case OrderAccepted:
		subject = "Order " + m.OrderNumber + " accepted by " + m.ShopName
		d.Headline = "Your order was accepted."
		d.Message = m.ShopName + " accepted your order and will start preparing it."
	case OrderReady:
		subject = "Order " + m.OrderNumber + " is ready"
		d.Headline = "Your order is ready."
		if m.Fulfilment == "delivery" {
			d.Message = m.ShopName + " has your order ready for delivery."
		} else {
			d.Message = m.ShopName + " has your order ready. You can pick it up at the shop."
		}
	case OrderRejected:
		subject = "Order " + m.OrderNumber + " was not accepted"
		d.Headline = "Your order was not accepted."
		d.Message = m.ShopName + " could not accept your order. If you paid already, contact the shop for a refund."
		d.NoteLabel = "Reason"
	case OrderCancelled:
		subject = "Order " + m.OrderNumber + " cancelled"
		d.Headline = "Your order was cancelled."
		d.Message = "Order " + m.OrderNumber + " at " + m.ShopName + " was cancelled. If you paid already, contact the shop for a refund."
		d.NoteLabel = "Reason"
	case OrderExpired:
		subject = "Order " + m.OrderNumber + " expired"
		d.Headline = "Your order expired."
		d.Message = m.ShopName + " did not respond to your order within 24 hours, so it was closed. If you paid already, contact the shop for a refund."
	case OrderPaymentNotReceived:
		subject = "Payment for order " + m.OrderNumber + " not received"
		d.Headline = "The shop has not received your payment."
		d.Message = m.ShopName + " could not find your payment for order " + m.OrderNumber + ". Check the payment in your app and update the reference on the order page, or contact the shop."
		d.NoteLabel = "Note from the shop"
	default:
		return fmt.Errorf("notification: unknown order event %q", ev)
	}
	if d.NoteLabel == "" {
		d.NoteLabel = "Note"
	}
	var text, html bytes.Buffer
	if err := orderText.Execute(&text, d); err != nil {
		return fmt.Errorf("notification: render order text: %w", err)
	}
	if err := orderHTML.Execute(&html, d); err != nil {
		return fmt.Errorf("notification: render order html: %w", err)
	}
	if err := e.sender.Send(ctx, mailer.Message{To: m.To, Subject: subject, Text: text.String(), HTML: html.String()}); err != nil {
		return fmt.Errorf("notification: send order %s: %w", ev, err)
	}
	return nil
}

var orderText = texttemplate.Must(texttemplate.New("order").Parse(`Hello{{if .Name}} {{.Name}}{{end}},

{{.Headline}}

{{.Message}}
{{if .Note}}
{{.NoteLabel}}: {{.Note}}
{{end}}
{{range .Details}}{{index . 0}}: {{index . 1}}
{{end}}
{{.LinkLabel}}: {{.Link}}

--
AVENZA · Shop smarter, locally.
This is an automated message; please don't reply.
`))

var orderHTML = htmltemplate.Must(htmltemplate.New("order").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"></head>
<body style="margin:0;padding:0;background:#F8FAFC;font-family:Arial,Helvetica,sans-serif;color:#1E293B;">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="background:#F8FAFC;padding:24px 12px;">
<tr><td align="center">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="max-width:520px;background:#FFFFFF;border:1px solid #E2E8F0;border-radius:16px;">
<tr><td style="background:#0A7BBF;border-radius:16px 16px 0 0;padding:20px 28px;color:#FFFFFF;font-size:20px;font-weight:bold;letter-spacing:1px;">AVENZA</td></tr>
<tr><td style="padding:28px;font-size:15px;line-height:1.6;">
<p style="margin:0 0 16px;">Hello{{if .Name}} {{.Name}}{{end}},</p>
<p style="margin:0 0 8px;font-weight:bold;">{{.Headline}}</p>
<p style="margin:0 0 16px;">{{.Message}}</p>
{{if .Note}}<p style="margin:0 0 16px;padding:12px;background:#F8FAFC;border:1px solid #E2E8F0;border-radius:12px;"><strong>{{.NoteLabel}}:</strong> {{.Note}}</p>{{end}}
<table role="presentation" cellpadding="0" cellspacing="0" style="margin:0 0 16px;font-size:14px;">
{{range .Details}}<tr><td style="padding:2px 16px 2px 0;color:#475569;">{{index . 0}}</td><td style="padding:2px 0;">{{index . 1}}</td></tr>
{{end}}</table>
<p style="margin:24px 0;text-align:center;"><a href="{{.Link}}" style="display:inline-block;padding:12px 24px;background:#0A7BBF;color:#FFFFFF;text-decoration:none;border-radius:12px;font-weight:bold;">{{.LinkLabel}}</a></p>
</td></tr>
<tr><td style="padding:16px 28px;border-top:1px solid #E2E8F0;color:#475569;font-size:12px;">AVENZA · Shop smarter, locally.<br>This is an automated message; please don't reply.</td></tr>
</table></td></tr></table></body></html>`))
