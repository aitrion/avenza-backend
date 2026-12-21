//go:build integration

package integration

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.uber.org/zap"

	"github.com/mr-keshavraj/avenza-backend/internal/app"
	"github.com/mr-keshavraj/avenza-backend/internal/auth"
	"github.com/mr-keshavraj/avenza-backend/internal/invitation"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/config"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/database"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/mailer"
	"github.com/mr-keshavraj/avenza-backend/internal/platform/password"
)

// env is one isolated application on a fresh database.
type env struct {
	t    *testing.T
	db   *database.Mongo
	app  *app.App
	mail *mailer.Memory
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func connect(t *testing.T) *database.Mongo {
	t.Helper()
	uri := os.Getenv("TEST_MONGO_URI")
	if uri == "" {
		t.Skip("TEST_MONGO_URI not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := database.Connect(ctx, config.MongoConfig{
		URI: uri, Database: "avenza_it_" + randomHex(6), ConnectTimeout: 10 * time.Second, PingTimeout: 2 * time.Second,
	}, "avenza-integration-test")
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	// Bills, cancellations and khata payments run in multi-document
	// transactions, which a standalone mongod rejects.
	if err := db.CheckTransactions(ctx); err != nil {
		_ = db.Disconnect(ctx)
		t.Fatalf("TEST_MONGO_URI must point at a replica set (transactions are required; run `make docker-up`, "+
			"or start mongod with --replSet rs0 and run rs.initiate()): %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = db.DB().Drop(ctx)
		_ = db.Disconnect(ctx)
	})
	return db
}

func testConfig() config.Config {
	return config.Config{
		App:  config.AppConfig{Name: "avenza-it", Env: config.EnvTest, WebOrigin: "http://localhost:3000"},
		HTTP: config.HTTPConfig{BodyLimitBytes: 1 << 20, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 10 * time.Second},
		CORS: config.CORSConfig{AllowedOrigins: []string{"http://localhost:3000"}},
		Auth: config.AuthConfig{JWTAccessSecret: randomHex(32), OTPHMACSecret: randomHex(32), CookieSecure: true},
	}
}

func newEnv(t *testing.T) *env {
	t.Helper()
	db := connect(t)
	cfg := testConfig()
	mem := mailer.NewMemory()
	fast := password.Params{MemoryKiB: 64, Iterations: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	a, err := app.New(context.Background(), cfg, db, zap.NewNop(), app.Options{
		Version: "it", Started: time.Now(), Sender: mem, PasswordParams: &fast,
		// No grace period, so a replayed refresh token is treated as theft at once.
		AuthConfig: func(c *auth.Config) { c.ReuseGrace = 0 },
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	return &env{t: t, db: db, app: a, mail: mem}
}

// response is a decoded API response.
type response struct {
	status  int
	header  http.Header
	cookies []*http.Cookie
	raw     []byte
	body    map[string]any
}

func (r response) data() map[string]any {
	d, _ := r.body["data"].(map[string]any)
	return d
}

func (r response) errorCode() string {
	e, _ := r.body["error"].(map[string]any)
	code, _ := e["code"].(string)
	return code
}

func (r response) cookie(name string) *http.Cookie {
	for _, c := range r.cookies {
		if c.Name == name {
			return c
		}
	}
	return nil
}

type reqOpt func(*http.Request)

func bearer(token string) reqOpt {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
}

func header(k, v string) reqOpt { return func(r *http.Request) { r.Header.Set(k, v) } }

func withCookie(c *http.Cookie) reqOpt {
	return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value}) }
}

// do sends a request. A nil body sends no body and no Content-Type.
func (e *env) do(method, path string, body any, opts ...reqOpt) response {
	e.t.Helper()
	return doOn(e.t, e.app.HTTP, method, path, body, opts...)
}

func doOn(t *testing.T, a *fiber.App, method, path string, body any, opts ...reqOpt) response {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, o := range opts {
		o(req)
	}
	resp, err := a.Test(req, fiber.TestConfig{Timeout: 15 * time.Second})
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	r := response{status: resp.StatusCode, header: resp.Header, cookies: resp.Cookies(), raw: raw}
	_ = json.Unmarshal(raw, &r.body)
	return r
}

var codeRe = regexp.MustCompile(`\b(\d{6})\b`)

// lastCode returns the 6-digit code from the newest email to addr.
func (e *env) lastCode(addr string) string {
	e.t.Helper()
	m, ok := e.mail.LastTo(addr)
	if !ok {
		e.t.Fatalf("no email to %s", addr)
	}
	code := codeRe.FindString(m.Text)
	if code == "" {
		e.t.Fatalf("no code in email %q", m.Subject)
	}
	return code
}

var inviteRe = regexp.MustCompile(`/invite/([A-Za-z0-9_-]+)`)

func (e *env) lastInviteToken(addr string) string {
	e.t.Helper()
	m, ok := e.mail.LastTo(addr)
	if !ok {
		e.t.Fatalf("no email to %s", addr)
	}
	match := inviteRe.FindStringSubmatch(m.Text)
	if match == nil {
		e.t.Fatalf("no invitation link in email %q", m.Subject)
	}
	return match[1]
}

// signUp registers and verifies a customer, returning the session data.
func (e *env) signUp(name, email, phone, pw string, opts ...reqOpt) response {
	e.t.Helper()
	r := e.do(http.MethodPost, "/api/v1/auth/register", map[string]any{"name": name, "email": email, "phone": phone, "password": pw}, opts...)
	if r.status != http.StatusAccepted {
		e.t.Fatalf("register %s: %d %s", email, r.status, r.raw)
	}
	r = e.do(http.MethodPost, "/api/v1/auth/verify-email", map[string]any{"email": email, "code": e.lastCode(email)}, opts...)
	if r.status != http.StatusOK {
		e.t.Fatalf("verify %s: %d %s", email, r.status, r.raw)
	}
	return r
}

// insertShop writes a minimal shop document (the shop module's write side arrives in M2).
func (e *env) insertShop(name, status, validFrom, validTo string) bson.ObjectID {
	e.t.Helper()
	id := bson.NewObjectID()
	doc := bson.D{{Key: "_id", Value: id}, {Key: "name", Value: name}, {Key: "status", Value: status}}
	if validFrom != "" {
		doc = append(doc, bson.E{Key: "validFrom", Value: validFrom})
	}
	if validTo != "" {
		doc = append(doc, bson.E{Key: "validTo", Value: validTo})
	}
	if _, err := e.db.DB().Collection("shops").InsertOne(context.Background(), doc); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *env) countAudit(action string) int64 {
	e.t.Helper()
	n, err := e.db.DB().Collection("audit_logs").CountDocuments(context.Background(), bson.D{{Key: "action", Value: action}})
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

type invitationCreate = invitation.CreateInput

func hashFor(t *testing.T, plain string) string {
	t.Helper()
	h, err := password.NewHasher(context.Background(), password.Params{MemoryKiB: 64, Iterations: 1, Threads: 1, SaltLen: 16, KeyLen: 32})
	if err != nil {
		t.Fatal(err)
	}
	enc, err := h.Hash(context.Background(), plain)
	if err != nil {
		t.Fatal(err)
	}
	return enc
}

// newAppOn wires a second application on e's database.
func newAppOn(t *testing.T, e *env) (*app.App, error) {
	t.Helper()
	fast := password.Params{MemoryKiB: 64, Iterations: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	return app.New(context.Background(), testConfig(), e.db, zap.NewNop(), app.Options{Sender: mailer.NewMemory(), PasswordParams: &fast})
}
