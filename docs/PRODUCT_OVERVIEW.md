# AVENZA — Product Overview

## What AVENZA is

AVENZA is a multi-shop retail platform. It combines two things:

- **Shop operations**: point-of-sale billing, inventory and customer management.
- **A local marketplace**: customers discover nearby shops and place pickup orders.

Each shop controls its own business data. A customer has one account and can shop at any number of shops.

The initial marketplace flow is **order online and pay at the shop on pickup**. Online payments and delivery come later, once pilots have validated them.

## Target users

| User | Who they are | What they need |
|---|---|---|
| Customer | Local shoppers | Find nearby shops by PIN code, see what's in stock at what price, reserve items for pickup |
| Shop Owner / Admin | Small and medium retail owners (kirana, pharmacy, stationery, electronics, etc.) | Fast billing, accurate stock, GST-ready invoices, staff control, sales visibility, a new online channel |
| Shop Manager | Trusted staff | Day-to-day operations (orders, stock adjustments, reports) within granted permissions |
| Cashier / Employee | Counter staff | Fast product search, barcode billing, customer lookup, nothing they are not allowed to touch |
| Platform Super Admin | AVENZA operations team | Onboard shops, manage plans, keep the platform healthy, investigate issues with an audit trail |

## Applications

| Application | Platform | Purpose |
|---|---|---|
| AVENZA Customer | Next.js website (`/`) and Flutter Android/iOS app | Discover shops, browse products, cart, pickup orders, order history, profile |
| AVENZA Business | Next.js dashboard and POS (`/business`) | Products, inventory, billing, invoices, customers, orders, staff, reports, settings |
| AVENZA Business Mobile (planned) | Flutter Android/iOS app | Owner dashboard, order alerts and actions, stock lookup, selected permitted tasks. Full POS stays on web and tablet. |
| AVENZA Super Admin | Next.js console (`/platform-admin`) | Shop onboarding, shop directory and status, users, plans, platform reports, audit |

All clients use **one versioned Go API** (`/api/v1`), so the web and mobile apps always apply the same billing, stock and permission rules.

## Core workflows

### 1. Shop onboarding
1. Super Admin creates the shop record (business details, address and PIN code, GST details).
2. The system sends a secure invitation to the initial Shop Admin. A permanent password is never emailed.
3. The Shop Admin accepts the invitation, sets a password, completes the shop profile, configures tax and invoice settings, and invites staff.
4. The Shop Admin adds products and opening stock. The shop becomes visible on the marketplace only after the required setup is complete.

### 2. POS billing
1. The cashier opens the active shop and searches by name, SKU or barcode.
2. The backend returns the authoritative product, price, tax and stock.
3. The cashier sets quantities, customer, discounts (if permitted) and payment method.
4. The backend validates permissions, prices, discounts and stock, calculates the totals, and assigns the next invoice number.
5. The bill is saved, stock is deducted atomically, and stock movements are recorded.
6. The invoice is displayed, printed or downloaded. Cancellations and returns go through a controlled reversal workflow.

### 3. Customer pickup order
1. The customer signs in, enters a PIN code and sees participating shops.
2. The customer picks a shop, browses its catalogue and builds a cart. A cart holds items from one shop only.
3. The backend re-checks price, shop availability and stock, then creates the order and **reserves stock**.
4. The shop accepts or rejects the order. A rejection, cancellation or expiry releases the reserved stock exactly once.
5. The shop marks the order ready. The customer collects it and pays at the shop, and the order is completed.

### 4. Inventory reconciliation
POS bills, online orders, returns and manual adjustments all go through one inventory model. Every change writes an append-only stock movement, so current stock can always be reconciled against history. Stock never goes negative.

## Business rules

1. A customer can buy from multiple shops with one account.
2. One shop must never access another shop's private data.
3. Employee permissions are enforced by the Go backend, not just hidden in the frontend. For example, an employee must not be able to delete inventory or change GST settings by calling the API directly.
4. Online orders and offline bills update the same inventory.
5. Stock must never go negative due to concurrent orders or bills.
6. Cancelled orders release reserved stock.
7. Every bill has a unique invoice number within its shop's numbering system.
8. GST calculations are validated against applicable Indian tax requirements.
9. Important changes are recorded in audit logs.

## Principles

- Build a small, reliable product that real shops can use daily.
- Billing and inventory correctness and shop data isolation are non-negotiable.
- POS is web-first, because desktop and tablet use, printing and barcode scanners matter.
- The Flutter customer app is built after the API and the web customer flow are stable.
- Pilot with 2–3 shops before scaling. Free hosting tiers are for development and limited pilots, not dependable all-day POS.
- Start at **₹0/month** on free tiers (Netlify, Render, MongoDB Atlas M0, Cloudinary) and move to reliable paid hosting, backups, monitoring and a custom domain once real shops use AVENZA, without rewriting the application. See [HOSTING_AND_DEPLOYMENT.md](HOSTING_AND_DEPLOYMENT.md).
- Add complexity only when customers need it. That rules out microservices for now.

## Out of scope for MVP

Delivery, online payments, refunds to cards, coupons and loyalty, reviews, supplier and purchase orders, multi-branch inventory, accounting integrations, SMS OTP.

Source: `AVENZA_Complete_Product_Web_Mobile_Figma_and_Technical_Plan.pdf` (v2.0, 16 Dec 2026).
