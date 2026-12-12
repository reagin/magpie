package store

import "database/sql"

// CatpawConv is what t_conversations says of a conversation listed.
type CatpawConv struct {
	DB        *sql.DB `json:"-"`
	Title     string  `json:"-"`
	Workspace string  `json:"-"`
}

func (t Tokens) Sum() int { return t.Input + t.Output + t.CacheRead + t.CacheWrite }
