package store

import "database/sql"

// AlmaStore is Alma's database while a listing reads it, and the columns
// its version has.
type AlmaStore struct {
	Db                            *sql.DB         `json:"-"`
	Threads, Messages, Workspaces map[string]bool `json:"-"`
	Usage, Aux                    map[string]bool `json:"-"`
}
