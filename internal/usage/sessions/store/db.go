package store

import (
	"database/sql"
	"os"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

// UnixMilli is n milliseconds after the epoch, or the zero time for none.
func UnixMilli(n int64) time.Time {
	if n <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(n)
}

// FileExists says whether p is a regular file.
func FileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

// DBs are the databases open while List or Stats reads them, closed when
// the last of the reads using them is done (UseDBs).
var DBs = map[string]*sql.DB{}

// dbUsers is how many reads use DBs now. A read lets Mu go while it parses
// with them, and another read may then start and end: it must not close
// what the first is still reading (#2776).
var dbUsers int

// UseDBs counts a read, with Mu held, as a user of DBs until the release it
// returns is called, with Mu held again; the last to go closes them.
func UseDBs() (release func()) {
	dbUsers++
	return sync.OnceFunc(func() {
		if dbUsers--; dbUsers == 0 {
			CloseDBs()
		}
	})
}

// Snapshot readers also remove their temporary database when a scan ends.
var DBCleanup = map[string]func(){}

func OpenDB(path string) *sql.DB {
	if db := DBs[path]; db != nil {
		return db
	}
	db, err := provider.OpenReadOnly(path)
	if err != nil {
		return nil
	}
	db.SetMaxOpenConns(4)
	DBs[path] = db
	return db
}

func CloseDBs() {
	for p, db := range DBs {
		if done := DBCleanup[p]; done != nil {
			done()
			delete(DBCleanup, p)
		} else {
			db.Close()
		}
		delete(DBs, p)
	}
}
