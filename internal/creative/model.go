// Package creative stores versioned productions and resolves shared media for web and MCP.
package creative

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/internal/stitch"
)

// Item links to other project items by stable ID. Media bytes live outside the document.
type Item struct {
	ID     string         `json:"id"`
	Kind   string         `json:"kind"`
	Name   string         `json:"name"`
	Status string         `json:"status,omitempty"`
	Refs   []string       `json:"refs,omitempty"`
	Data   map[string]any `json:"data"`
}
type Project struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Revision int64           `json:"revision"`
	Items    map[string]Item `json:"items"`
}
type Service struct {
	writer           *db.Queries
	AllowVideo       func(string) bool
	Actor            stitch.Actor
	DB               *db.DatabaseConnection
	UserID, TenantID pgtype.UUID
}
type Result struct {
	Value any    `json:"value,omitempty"`
	MIME  string `json:"mime,omitempty"`
	Media []byte `json:"media,omitempty"`
}
type Action func(context.Context, Service, Project, map[string]any) (Result, error)
type actionSpec struct {
	Description string
	Write       bool
	Run         Action
}

var actions = map[string]actionSpec{}

func register(name, description string, write bool, run Action) {
	actions[name] = actionSpec{description, write, run}
}

var validators []func(Project) error
