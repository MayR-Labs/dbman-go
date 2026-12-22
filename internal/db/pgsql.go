package db

import (
	"context"
	"errors"

	"github.com/MayR-Labs/dbman-go/internal/config"
)

const identityAlways = "identity always"

func openPgSQL(context.Context, config.Connection, bool) (engine, string, error) {
	return nil, "", errors.New("not yet")
}

func openMySQL(context.Context, config.Connection, bool) (engine, string, error) {
	return nil, "", errors.New("not yet")
}
