package database

import (
	"context"
	"errors"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/mongo/readconcern"
	"go.mongodb.org/mongo-driver/v2/mongo/writeconcern"
)

// ErrTransactionsUnsupported means the deployment is a standalone mongod:
// multi-document transactions need a replica set (Atlas, or the local
// Docker single-node replica set).
var ErrTransactionsUnsupported = errors.New("database: transactions need a MongoDB replica set")

// Transactor runs functions inside MongoDB multi-document transactions.
type Transactor struct {
	client *mongo.Client
}

// NewTransactor creates a transactor for the client.
func NewTransactor(client *mongo.Client) *Transactor {
	return &Transactor{client: client}
}

// Transactor returns a transactor on this connection.
func (m *Mongo) Transactor() *Transactor { return NewTransactor(m.client) }

// InTransaction runs fn in a transaction (snapshot reads, majority
// writes). The driver retries fn on TransientTransactionError (for example
// a write conflict with a concurrent transaction) and retries the commit on
// UnknownTransactionCommitResult, so fn must be safe to run more than once:
// build every document inside fn, and send emails or audit entries only
// after InTransaction returns.
//
// Repositories join the transaction through the context fn receives. When
// ctx already carries a session, fn joins that transaction instead of
// starting a new one.
func (t *Transactor) InTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	if mongo.SessionFromContext(ctx) != nil {
		return fn(ctx)
	}
	sess, err := t.client.StartSession()
	if err != nil {
		return fmt.Errorf("database: start session: %w", err)
	}
	defer sess.EndSession(context.WithoutCancel(ctx))
	opts := options.Transaction().SetReadConcern(readconcern.Snapshot()).SetWriteConcern(writeconcern.Majority())
	_, err = sess.WithTransaction(ctx, func(sctx context.Context) (any, error) {
		return nil, fn(sctx)
	}, opts)
	if isNoReplicaSet(err) {
		return fmt.Errorf("%w: %w", ErrTransactionsUnsupported, err)
	}
	return err
}

// CheckTransactions reports ErrTransactionsUnsupported when the server is
// not a replica set member (or mongos).
func (m *Mongo) CheckTransactions(ctx context.Context) error {
	var hello bson.M
	if err := m.client.Database("admin").RunCommand(ctx, bson.D{{Key: "hello", Value: 1}}).Decode(&hello); err != nil {
		return fmt.Errorf("database: hello: %w", err)
	}
	if _, ok := hello["setName"]; ok {
		return nil
	}
	if msg, _ := hello["msg"].(string); msg == "isdbgrid" {
		return nil
	}
	return ErrTransactionsUnsupported
}

func isNoReplicaSet(err error) bool {
	var se mongo.ServerError
	// 20 = IllegalOperation ("Transaction numbers are only allowed on a
	// replica set member or mongos").
	return err != nil && errors.As(err, &se) && se.HasErrorCode(20)
}
