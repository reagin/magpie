package store

import "database/sql"

// OmbTask is what magpie reads of a conversation in bots.json.
type OmbTask struct {
	Title string `json:"-"`
	Cwd   string `json:"-"`
}

// OmbUse is one of usage/*.jsonl's rows.
type OmbUse struct {
	At         string `json:"at"`
	ThreadID   string `json:"threadId"`
	DriverKind string `json:"driverKind"`
	Model      string `json:"model"`
	Input      int    `json:"input"`
	Output     int    `json:"output"`
	Cached     int    `json:"cachedInput"`
	Written    int    `json:"cacheWrite"`
}

// OmbStore is OpenMausBot's data while a listing reads it.
type OmbStore struct {
	DB    *sql.DB             `json:"-"`
	Tasks map[string]OmbTask  `json:"-"`
	Usage map[string][]OmbUse `json:"-"`
}
