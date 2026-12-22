package rocketmq

import (
	"context"
	"errors"
	"fmt"
	"slices"

	rmq "github.com/apache/rocketmq-clients/golang/v5"
	"github.com/zeromicro/go-zero/core/logc"
	"gorm.io/gorm"
)

// TransactionalMessage is an event that must be published only if the local
// database transaction commits.
type TransactionalMessage struct {
	// Topic is the destination topic; it must be declared as a TRANSACTION
	// topic.
	Topic string
	// EventUID is the deterministic event identity (domain:aggregate-id). It is
	// both the message key used for check-back and the event_journal primary
	// key, which makes retries idempotent.
	EventUID string
	// Key additionally lands in the message keys so consumers see the domain
	// key (user id, conversation id, file id) as keys[1].
	Key string
	// ShardingKey is the FIFO message group. A transactional topic cannot be
	// FIFO, so this is normally empty.
	ShardingKey string
	// Body is the JSON payload.
	Body []byte
}

type journalTx func(ctx context.Context, db *gorm.DB, journal EventJournal, localTx func(ctx context.Context, tx *gorm.DB) error) error

type journalsTx func(ctx context.Context, db *gorm.DB, journals []EventJournal, localTx func(ctx context.Context, tx *gorm.DB) error) error

func gormJournalTx(ctx context.Context, db *gorm.DB, journal EventJournal, localTx func(ctx context.Context, tx *gorm.DB) error) error {
	return gormJournalsTx(ctx, db, []EventJournal{journal}, localTx)
}

func gormJournalsTx(ctx context.Context, db *gorm.DB, journals []EventJournal, localTx func(ctx context.Context, tx *gorm.DB) error) error {
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, journal := range journals {
			if err := InsertJournal(ctx, tx, journal); err != nil {
				return fmt.Errorf("rocketmq: record event journal %s: %w", journal.EventUID, err)
			}
		}
		return localTx(ctx, tx)
	})
}

// SendTransactional publishes m atomically with localTx.
//
// Order of operations (the broker protocol):
//
//  1. send the half message — invisible to consumers until resolved;
//  2. run localTx (plus the event_journal row) in one database transaction;
//  3. commit the half message, or roll it back when localTx failed.
//
// If step 3 is lost (network, crash) the broker later asks this producer, which
// answers from event_journal. If step 1 fails the local transaction never runs,
// so callers see the error and no business row is written.
func (p *Producer) SendTransactional(ctx context.Context, db *gorm.DB, m TransactionalMessage, localTx func(ctx context.Context, tx *gorm.DB) error) error {
	if p == nil {
		return errors.New("rocketmq: transactional publish requires a producer")
	}
	if db == nil {
		return errors.New("rocketmq: transactional publish requires a database handle")
	}
	if m.Topic == "" || m.EventUID == "" {
		return errors.New("rocketmq: transactional publish requires topic and event_uid")
	}
	if localTx == nil {
		return errors.New("rocketmq: transactional publish requires a local transaction")
	}
	// Without a journal the broker's check-back cannot resolve a lost commit,
	// so a half message could never be cleared: refuse instead of degrading.
	if p.journals.Load() == nil {
		return errors.New("rocketmq: transactional publish requires a journal checker")
	}

	keys := []string{m.EventUID}
	if m.Key != "" && m.Key != m.EventUID {
		keys = append(keys, m.Key)
	}
	msg := newSDKMessage(m.Topic, m.Body, "", m.ShardingKey, "")
	msg.SetKeys(keys...)

	transaction := p.producer.BeginTransaction()
	if _, err := p.producer.SendWithTransaction(ctx, msg, transaction); err != nil {
		return fmt.Errorf("rocketmq: send half message %s to %s: %w", m.EventUID, m.Topic, err)
	}

	err := p.journalTx(ctx, db, EventJournal{EventUID: m.EventUID, Topic: m.Topic, MsgKey: m.Key}, localTx)
	if err != nil {
		if rollbackErr := transaction.RollBack(); rollbackErr != nil {
			// The unresolved half message is discarded by the broker's check-back
			// (no journal row exists), so this is logged rather than surfaced.
			logc.Errorf(ctx, "rocketmq: rollback half message %s failed: %v", m.EventUID, rollbackErr)
		}
		return err
	}

	if commitErr := transaction.Commit(); commitErr != nil {
		// The rows are committed; the broker's check-back finds the journal row and
		// commits the message on its own.
		logc.Errorf(ctx, "rocketmq: commit half message %s failed, awaiting check-back: %v", m.EventUID, commitErr)
	}
	return nil
}

// SendTransactionalBatch publishes several transactional messages atomically
// with one local database transaction. All half messages are sent first; the
// local transaction writes every event_journal row plus the business rows; only
// then are the half messages committed. A failure rolls back every half
// message that was sent and never runs the local transaction when a half
// message cannot be sent.
func (p *Producer) SendTransactionalBatch(ctx context.Context, db *gorm.DB, messages []TransactionalMessage, localTx func(ctx context.Context, tx *gorm.DB) error) error {
	if p == nil {
		return errors.New("rocketmq: transactional publish requires a producer")
	}
	if db == nil {
		return errors.New("rocketmq: transactional publish requires a database handle")
	}
	if len(messages) == 0 {
		return errors.New("rocketmq: transactional publish requires at least one message")
	}
	if localTx == nil {
		return errors.New("rocketmq: transactional publish requires a local transaction")
	}
	if p.journals.Load() == nil {
		return errors.New("rocketmq: transactional publish requires a journal checker")
	}
	journals := make([]EventJournal, 0, len(messages))
	for _, m := range messages {
		if m.Topic == "" || m.EventUID == "" {
			return errors.New("rocketmq: transactional publish requires topic and event_uid")
		}
		journals = append(journals, EventJournal{EventUID: m.EventUID, Topic: m.Topic, MsgKey: m.Key})
	}

	transactions := make([]rmq.Transaction, 0, len(messages))
	sent := make([]TransactionalMessage, 0, len(messages))
	rollbackSent := func() {
		for i, tx := range slices.Backward(transactions) {
			if rollbackErr := tx.RollBack(); rollbackErr != nil {
				logc.Errorf(ctx, "rocketmq: rollback half message %s failed: %v", sent[i].EventUID, rollbackErr)
			}
		}
	}
	for _, m := range messages {
		keys := []string{m.EventUID}
		if m.Key != "" && m.Key != m.EventUID {
			keys = append(keys, m.Key)
		}
		msg := newSDKMessage(m.Topic, m.Body, "", m.ShardingKey, "")
		msg.SetKeys(keys...)
		transaction := p.producer.BeginTransaction()
		if _, err := p.producer.SendWithTransaction(ctx, msg, transaction); err != nil {
			rollbackSent()
			return fmt.Errorf("rocketmq: send half message %s to %s: %w", m.EventUID, m.Topic, err)
		}
		transactions = append(transactions, transaction)
		sent = append(sent, m)
	}

	if err := p.journalsTx(ctx, db, journals, localTx); err != nil {
		rollbackSent()
		return err
	}

	for i, transaction := range transactions {
		if commitErr := transaction.Commit(); commitErr != nil {
			logc.Errorf(ctx, "rocketmq: commit half message %s failed, awaiting check-back: %v", sent[i].EventUID, commitErr)
		}
	}
	return nil
}
