package store

import "database/sql"

// DimSession is what the listing says of a session.
type DimSession struct {
	Db      *sql.DB `json:"-"`
	Title   string  `json:"-"`
	Cwd     string  `json:"-"`
	Preview string  `json:"-"`
	Model   string  `json:"-"`
}
