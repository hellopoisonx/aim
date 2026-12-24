// Package dao is the GORM data-access layer for the aim_openapi database.
package dao

import (
	"context"
	"errors"

	"gorm.io/gorm"
)

var (
	ErrNotFound     = gorm.ErrRecordNotFound
	ErrDuplicateKey = gorm.ErrDuplicatedKey
	ErrConflict     = errors.New("openapi row state conflict")
)

const (
	columnStatus    = "status"
	columnUpdatedAt = "updated_at"
	columnRevokedAt = "revoked_at"
	columnLastError = "last_error"
)

type Store struct {
	db *gorm.DB
}

func New(db *gorm.DB) *Store { return &Store{db: db} }

func (s *Store) DB() *gorm.DB {
	if s == nil {
		return nil
	}
	return s.db
}

func (s *Store) WithTx(ctx context.Context, fn func(tx *Store) error) error {
	if s == nil || s.db == nil {
		return errors.New("openapi dao: database is not configured")
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(&Store{db: tx})
	})
}
