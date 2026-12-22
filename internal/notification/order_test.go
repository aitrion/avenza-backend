package notification

import (
	"context"
	"strings"
	"testing"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/mailer"
)

func TestRupees(t *testing.T) {
	for paise, want := range map[int64]string{
		0: "₹0.00", 5: "₹0.05", 11800: "₹118.00", 123450: "₹1,234.50", 12345678: "₹1,23,456.78", 1234567890: "₹1,23,45,678.90", -11850: "-₹118.50",
	} {
		if got := Rupees(paise); got != want {
			t.Errorf("Rupees(%d) = %q, want %q", paise, got, want)
		}
	}
}

func TestSendOrder(t *testing.T) {
	mem := mailer.NewMemory()
	e := NewEmailer(mem, "https://web.example")
	base := OrderEmail{
		To: "ravi@example.com", Name: "Ravi", ShopName: "Sharma Kirana", OrderNumber: "ORD-000042", CustomerName: "Ravi",
		GrandTotalPaise: 123450, ItemCount: 3, Fulfilment: "pickup", PaymentMode: "upi", Path: "/account/orders/abc",
	}
	tests := []struct {
		ev      OrderEvent
		note    string
		subject string
	}{
		{OrderPlaced, "Ring the bell", "New order ORD-000042 from Ravi"},
		{OrderAccepted, "", "Order ORD-000042 accepted by Sharma Kirana"},
		{OrderReady, "", "Order ORD-000042 is ready"},
		{OrderRejected, "Out of stock", "Order ORD-000042 was not accepted"},
		{OrderCancelled, "Closing early", "Order ORD-000042 cancelled"},
		{OrderExpired, "", "Order ORD-000042 expired"},
		{OrderPaymentNotReceived, "No credit seen", "Payment for order ORD-000042 not received"},
	}
	for _, tt := range tests {
		m := base
		m.Note = tt.note
		if err := e.SendOrder(context.Background(), tt.ev, m); err != nil {
			t.Fatalf("%s: %v", tt.ev, err)
		}
		msg, _ := mem.LastTo("ravi@example.com")
		if msg.Subject != tt.subject {
			t.Errorf("%s subject = %q", tt.ev, msg.Subject)
		}
		for _, part := range []string{"ORD-000042", "₹1,234.50", "https://web.example/account/orders/abc", tt.note} {
			if !strings.Contains(msg.Text, part) || !strings.Contains(msg.HTML, part) {
				t.Errorf("%s: %q missing", tt.ev, part)
			}
		}
	}
	if err := e.SendOrder(context.Background(), OrderEvent("bogus"), base); err == nil {
		t.Error("unknown event accepted")
	}
}
