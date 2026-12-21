# AVENZA — Product Overview

## What AVENZA is

AVENZA is a retail billing, inventory and local shopping platform. It connects shop owners, their employees and customers through one system:

- **Shop operations**: POS billing with A4 invoices, inventory, shop customers, a per-shop **Khata Book** (customer credit ledger), employees and reports.
- **A local marketplace**: customers discover shops by PIN code, compare prices, order online for pickup (pay at the shop) or delivery (cash on delivery), and see every bill and Khata balance from every shop in one account.

Each shop's data is isolated. A customer has one account across all shops.

Requirements: [V1_PLAN.md](V1_PLAN.md). Engineering decisions D1–D18: `avenza/V1_BUILD_SPEC.md`.

## Users

| User | Who they are | What they need |
|---|---|---|
| Super Admin | AVENZA operations team | Onboard shops, set shop validity, invite shop owners, suspend or reactivate shops, view customers, platform settings |
| Shop Owner | Owner of one or more shops | Full control of their own shop: profile, GST and invoice settings, billing, inventory, customers, Khata, employees, online orders, reports |
| Shop Employee | Counter staff created by the owner | Fast billing, customer lookup by phone, their own bill history, read-only Khata balances. Nothing else unless the owner grants it. |
| Customer | Local shoppers | Register, find shops by PIN code, compare prices, place pickup or delivery orders, see bills and Khata balances across shops |

One person can hold several of these roles with a single account, for example an employee of one shop who also shops on the marketplace.

## Applications

| Application | Platform | Purpose |
|---|---|---|
| AVENZA Customer | Next.js website (`/`, `/account`); Flutter app later | Marketplace, cart, checkout, orders, bills, Khata |
| AVENZA Business | Next.js dashboard and POS (`/business`) | Dashboard, billing, invoices, products, inventory, customers, Khata, employees, orders, reports, settings |
| AVENZA Super Admin | Next.js console (`/platform-admin`) | Shops, validity and status, owner invitations, customers, platform settings |

All clients use **one versioned Go API** (`/api/v1`). One login page serves everyone; the API response tells the client where to send the user.

## Core workflows

### Shop onboarding
1. Super Admin enters the shop: name, owner name and PIN code (mandatory), owner email (for the invitation), phone, optional GST number, address, state, district, city, optional map location, and validity dates.
2. The owner receives an invitation email and sets a password. A password is never emailed.
3. The owner completes the shop profile, GST and invoice settings, adds products and stock, and invites employees the same way.
4. Outside the validity dates, or while suspended, the shop's staff are locked out and the shop is hidden from the marketplace.

### POS billing
1. An employee or owner searches the customer by phone (or adds one, where permitted) and adds products by name, SKU or barcode.
2. The backend calculates subtotal, discounts and GST (CGST/SGST), assigns the next invoice number and deducts stock atomically, exactly once.
3. Payment is cash, UPI, card or other, fully paid, partly paid or pending. Any unpaid amount becomes a Khata debit for that customer.
4. The A4 invoice is generated in the browser from the server's bill data, then downloaded or printed.
5. If the customer's phone matches a registered AVENZA user, the bill appears in that user's account.

### Khata Book
Each shop keeps a ledger per customer: debits (bill dues and credit sales) and payments (full or partial, optionally against a bill). Only the owner records entries; employees can view balances. Customers see their own balances per shop, read-only.

### Online order
1. The customer picks a shop, fills a single-shop cart and checks out.
2. The backend re-prices the cart, calculates tax and totals, and reserves stock. There is no payment gateway in V1: the customer pays at the shop on pickup, or cash on delivery where the shop offers delivery.
3. The shop moves the order through placed → accepted → preparing → ready → completed, or rejects or cancels it; an order not accepted in time expires. Rejection, cancellation or expiry releases the reserved stock exactly once.
4. On completion the shop records the payment method and amount paid, and a bill is created from the order (the reserved stock is fulfilled, never deducted twice). Any unpaid amount goes to the customer's Khata like any bill.

## Business rules

See section 5 of [V1_PLAN.md](V1_PLAN.md). The most important: shop data isolation, permissions enforced only by the backend, stock deducted exactly once and never negative, invoice numbers unique per shop, order stock reservations released exactly once, and shop access bound to validity dates and status.

## Principles

- Build a small, reliable product that real shops can use daily. Billing, inventory and Khata correctness and shop data isolation are non-negotiable.
- The web platform comes first; the Flutter apps reuse the same API later.
- Start at ₹0/month on free tiers and move to paid hosting once shops depend on AVENZA, without rewriting the application. See [HOSTING_AND_DEPLOYMENT.md](HOSTING_AND_DEPLOYMENT.md).
- Add complexity only when customers need it.

## Out of scope for V1

Delivery logistics, SMS OTP and phone verification, coupons and loyalty, reviews and ratings, supplier and purchase orders, multi-branch inventory, accounting integrations, subscription plans and automated billing of shops, custom shop roles beyond owner and employee, and the Flutter apps (phase 14).
