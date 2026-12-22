// Package app is the composition root: it constructs every repository,
// service and handler with plain constructor injection and assembles the
// HTTP server. cmd/api calls it; integration tests call it with an
// in-memory mailer and cheap password hashing.
package app

import (
	"context"
	"fmt"
	"time"

	"github.com/gofiber/fiber/v3"
	"go.uber.org/zap"

	"github.com/mr-keshavraj/avenza-backend/internal/account"
	"github.com/mr-keshavraj/avenza-backend/internal/admin"
	"github.com/mr-keshavraj/avenza-backend/internal/audit"
	"github.com/mr-keshavraj/avenza-backend/internal/auth"
	"github.com/mr-keshavraj/avenza-backend/internal/billing"
	"github.com/mr-keshavraj/avenza-backend/internal/catalog"
	"github.com/mr-keshavraj/avenza-backend/internal/counter"
	"github.com/mr-keshavraj/avenza-backend/internal/customer"
	"github.com/mr-keshavraj/avenza-backend/internal/health"
	"github.com/mr-keshavraj/avenza-backend/internal/inventory"
	"github.com/mr-keshavraj/avenza-backend/internal/invitation"
	"github.com/mr-keshavraj/avenza-backend/internal/khata"
	"github.com/mr-keshavraj/avenza-backend/internal/marketplace"
	"github.com/mr-keshavraj/avenza-backend/internal/membership"
	"github.com/mr-keshavraj/avenza-backend/internal/notification"
	"github.com/mr-keshavraj/avenza-backend/internal/order"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/config"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/database"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/httpx"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/mailer"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/middleware"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/password"
	"github.com/mr-keshavraj/avenza-backend/internal/platformsettings"
	"github.com/mr-keshavraj/avenza-backend/internal/report"
	"github.com/mr-keshavraj/avenza-backend/internal/server"
	"github.com/mr-keshavraj/avenza-backend/internal/shop"
	"github.com/mr-keshavraj/avenza-backend/internal/shop/shophttp"
	"github.com/mr-keshavraj/avenza-backend/internal/staff"
	"github.com/mr-keshavraj/avenza-backend/internal/user"
)

// Options adjust construction for tests.
type Options struct {
	Version string
	Started time.Time
	// Sender overrides the mail transport. Defaults to SMTP, or an in-memory
	// sender under APP_ENV=test.
	Sender mailer.Sender
	// PasswordParams overrides argon2id costs (tests use cheap parameters).
	PasswordParams *password.Params
	// AuthConfig adjusts token and OTP settings after defaults are applied.
	AuthConfig func(*auth.Config)
}

// App is the assembled application.
type App struct {
	HTTP *fiber.App

	// Services exposed for operator tools, later milestones and tests.
	Users       *user.Service
	Memberships *membership.Service
	Invitations *invitation.Service
	Auth        *auth.Service
	Shops       *shop.Service
	Staff       *staff.Service
	Admin       *admin.Service
	Platform    *platformsettings.Service
	Audit       *audit.Service
	Catalog     *catalog.Service
	Inventory   *inventory.Service
	Customers   *customer.Service
	Billing     *billing.Service
	Khata       *khata.Service
	Reports     *report.Service
	Marketplace *marketplace.Service
	Account     *account.Service
	Orders      *order.Service
	// OrderSweeper expires stale placed orders. cmd/api starts and stops
	// it; tests drive Orders.ExpireDue directly.
	OrderSweeper *order.Sweeper
	Sender       mailer.Sender
	// AuthMiddleware and TenantContext are the seams shop-scoped routes
	// mount (Authenticate -> TenantContext -> membership.RequirePermission).
	AuthMiddleware *auth.Middleware
	TenantContext  fiber.Handler
}

type indexer interface {
	EnsureIndexes(ctx context.Context) error
}

// New wires the application and creates MongoDB indexes (idempotent).
func New(ctx context.Context, cfg config.Config, db *database.Mongo, log *zap.Logger, opts Options) (*App, error) {
	mdb := db.DB()

	auditRepo := audit.NewRepository(mdb)
	userRepo := user.NewRepository(mdb)
	membershipRepo := membership.NewRepository(mdb)
	invitationRepo := invitation.NewRepository(mdb)
	sessionRepo := auth.NewSessionRepository(mdb)
	otpRepo := auth.NewOTPRepository(mdb)
	shopRepo := shop.NewRepository(mdb)
	shopAssets := shop.NewAssetRepository(mdb)
	counterRepo := counter.NewRepository(mdb)
	categoryRepo := catalog.NewCategoryRepository(mdb)
	productRepo := catalog.NewProductRepository(mdb)
	inventoryRepo := inventory.NewRepository(mdb)
	customerRepo := customer.NewRepository(mdb)
	billRepo := billing.NewRepository(mdb)
	khataRepo := khata.NewRepository(mdb)
	orderRepo := order.NewRepository(mdb)

	ictx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for _, r := range []indexer{auditRepo, userRepo, membershipRepo, invitationRepo, sessionRepo, otpRepo, shopRepo, shopAssets,
		counterRepo, categoryRepo, productRepo, inventoryRepo, customerRepo, billRepo, khataRepo, orderRepo} {
		if err := r.EnsureIndexes(ictx); err != nil {
			return nil, err
		}
	}

	params := password.DefaultParams
	if opts.PasswordParams != nil {
		params = *opts.PasswordParams
	}
	hasher, err := password.NewHasher(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("app: password hasher: %w", err)
	}

	sender := opts.Sender
	if sender == nil {
		if cfg.App.IsTest() {
			sender = mailer.NewMemory()
		} else {
			sender = mailer.NewSMTP(cfg.SMTP)
		}
	}
	emailer := notification.NewEmailer(sender, cfg.App.WebOrigin)

	auditSvc := audit.NewService(auditRepo, log)
	// D12: when a verified account's phone changes, shop customers with
	// that phone are linked to it (the linker needs only the customer
	// repository, so it is built before the user service).
	userSvc := user.NewService(userRepo, auditSvc, user.WithPhoneLinker(customer.NewLinker(customerRepo, log)))
	platformSvc := platformsettings.NewService(platformsettings.NewRepository(mdb), auditSvc)
	// The directory (shop name/status/validity) is built first: memberships
	// and invitations need it, and the shop service needs staff, which
	// needs memberships and invitations.
	shopDir := shop.NewDirectory(shopRepo)
	membershipSvc := membership.NewService(membershipRepo, shopDir)
	invitationSvc := invitation.NewService(invitation.Deps{
		Store: invitationRepo, Users: userSvc, Memberships: membershipSvc, Shops: shopDir,
		Mailer: emailer, Hasher: hasher, Audit: auditSvc, Logger: log,
	})
	staffSvc := staff.NewService(staff.Deps{Members: membershipSvc, Invitations: invitationSvc, Users: userSvc, Audit: auditSvc})
	shopSvc := shop.NewService(shop.Deps{
		Directory: shopDir, Repo: shopRepo, Assets: shopAssets, Owners: staffSvc, Platform: platformSvc, Audit: auditSvc,
	})
	adminSvc := admin.NewService(admin.Deps{
		Shops: shopSvc, Staff: staffSvc, Users: userSvc, Members: membershipSvc, AuditLog: auditRepo, Audit: auditSvc,
	})

	// Inventory resolves products through the catalogue's repository; the
	// catalogue changes stock only through the inventory service.
	inventorySvc := inventory.NewService(inventory.Deps{
		Repo: inventoryRepo, Products: productRepo, Users: userSvc, Audit: auditSvc, Logger: log,
	})
	catalogSvc := catalog.NewService(catalog.Deps{
		Categories: categoryRepo, Products: productRepo, Stock: inventorySvc, Sequences: counterRepo, Shops: shopSvc, Audit: auditSvc,
	})

	// Bills, cancellations and khata payments are multi-document
	// transactions. Khata posts entries through the ledger, which billing
	// also uses inside its bill transactions; khata allocates payments to
	// bill dues through the billing service.
	tx := db.Transactor()
	customerSvc := customer.NewService(customerRepo, userSvc)
	ledger := khata.NewLedger(khataRepo, customerSvc)
	billingSvc := billing.NewService(billing.Deps{
		Repo: billRepo, Products: catalogSvc, Stock: inventorySvc, Sequences: counterRepo, Shops: shopSvc,
		Customers: customerSvc, Ledger: ledger, Tx: tx, Users: userSvc, Audit: auditSvc, Allocations: ledger,
	})
	khataSvc := khata.NewService(khata.Deps{
		Repo: khataRepo, Ledger: ledger, Accounts: customerSvc, Bills: billingSvc, Tx: tx, Users: userSvc, Audit: auditSvc,
	})
	// Online orders reserve, release and fulfil stock through the
	// inventory service and bill completed orders through billing.
	orderSvc := order.NewService(order.Deps{
		Repo: orderRepo, Shops: shopSvc, Platform: platformSvc, Members: membershipSvc, Users: userSvc,
		Products: catalogSvc, Stock: inventorySvc, Sequences: counterRepo, Bills: billingSvc, Customers: customerSvc,
		Tx: tx, Audit: auditSvc, Notifier: emailer, Logger: log,
	})
	orderSweeper := order.NewSweeper(orderSvc, log)
	// The customer's own bills and khata (D12-linked shop customers).
	accountSvc := account.NewService(account.Deps{
		Users: userSvc, Customers: customerSvc, Bills: billingSvc, Khata: khataSvc, Shops: shopDir,
	})
	// Dashboards and reports compose the owning modules' read models.
	reportSvc := report.NewService(report.Deps{
		Bills: billingSvc, Catalog: catalogSvc, Stock: inventorySvc, Customers: customerSvc, Khata: khataSvc, Orders: orderSvc,
	})

	// Bills stored before payment.paidAtBillPaise existed get it from their
	// paidPaise minus khata allocations (idempotent; a no-op once done).
	bctx, bcancel := context.WithTimeout(ctx, 2*time.Minute)
	defer bcancel()
	if res, err := billingSvc.BackfillPaidAtBill(bctx); err != nil {
		return nil, fmt.Errorf("app: backfill paidAtBillPaise: %w", err)
	} else if res.Updated > 0 || res.Skipped > 0 {
		log.Info("backfilled bills.payment.paidAtBillPaise",
			zap.Int("updated", res.Updated), zap.Int("clamped", res.Clamped), zap.Int("skipped", res.Skipped))
	}

	authCfg := auth.DefaultConfig(cfg.Auth.JWTAccessSecret, cfg.Auth.JWTAccessSecretPrevious, cfg.Auth.OTPHMACSecret)
	if opts.AuthConfig != nil {
		opts.AuthConfig(&authCfg)
	}
	authSvc := auth.NewService(auth.Deps{
		Config: authCfg, Limits: auth.DefaultLimits(),
		Sessions: sessionRepo, OTPs: otpRepo, Users: userSvc, Invitations: invitationSvc,
		Hasher: hasher, Mailer: emailer, Audit: auditSvc, Logger: log,
	})
	// The public marketplace composes shop and catalogue read models.
	marketSvc := marketplace.NewService(shopSvc, catalogSvc)
	publicLimiter := marketplace.NewPublicLimiter()

	authMW := auth.NewMiddleware(authSvc)
	authn := authMW.Authenticate
	superAdmin := auth.RequirePlatformRole(user.PlatformRoleSuperAdmin) //nolint:contextcheck // builds a middleware; each request supplies its own context
	tenant := membership.TenantContext(membershipSvc)                   //nolint:contextcheck // builds a middleware; each request supplies its own context

	validator := httpx.NewValidator()
	httpApp := server.New(server.Deps{
		Config: cfg,
		Logger: log,
		Health: health.NewHandler(health.NewService(db, opts.Version, opts.Started), log),
		Modules: []server.Module{
			auth.NewHandler(authSvc, validator, authn, auth.HandlerConfig{
				CookiePath: server.APIPrefix + "/auth", CookieSecure: cfg.Auth.CookieSecure,
			}),
			user.NewHandler(userSvc, validator, authn),
			membership.NewHandler(membershipSvc, authn),
			admin.NewHandler(adminSvc, validator, authn, superAdmin),
			platformsettings.NewHandler(platformSvc, validator, authn, superAdmin),
			shophttp.NewHandler(shopSvc, validator, authn, tenant, middleware.RateLimitByIP(publicLimiter, "marketplace")),
			staff.NewHandler(staffSvc, validator, authn, tenant),
			catalog.NewHandler(catalogSvc, validator, authn, tenant),
			inventory.NewHandler(inventorySvc, authn, tenant),
			customer.NewHandler(customerSvc, validator, authn, tenant),
			billing.NewHandler(billingSvc, validator, authn, tenant),
			khata.NewHandler(khataSvc, validator, authn, tenant),
			report.NewHandler(reportSvc, authn, tenant),
			marketplace.NewHandler(marketSvc, authn, publicLimiter),
			account.NewHandler(accountSvc, authn),
			order.NewHandler(orderSvc, validator, authn, tenant),
		},
	})

	return &App{
		HTTP:  httpApp,
		Users: userSvc, Memberships: membershipSvc, Invitations: invitationSvc, Auth: authSvc,
		Shops: shopSvc, Staff: staffSvc, Admin: adminSvc, Platform: platformSvc, Audit: auditSvc, Sender: sender,
		Catalog: catalogSvc, Inventory: inventorySvc, Customers: customerSvc, Billing: billingSvc, Khata: khataSvc,
		Reports:        reportSvc,
		Marketplace:    marketSvc,
		Account:        accountSvc,
		Orders:         orderSvc,
		OrderSweeper:   orderSweeper,
		AuthMiddleware: authMW,
		TenantContext:  tenant,
	}, nil
}
