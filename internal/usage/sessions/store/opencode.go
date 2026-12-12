package store

// OcInfo is a session as OpenCode keeps it, a row or a file.
type OcInfo struct {
	ID        string `json:"id"`
	ParentID  string `json:"parentID"`
	Directory string `json:"directory"`
	Title     string `json:"title"`
	Time      struct {
		Created int64 `json:"created"`
		Updated int64 `json:"updated"`
	} `json:"time"`
}

// OcStore is where OpenCode keeps its sessions: its database or its files.
type OcStore interface {
	Info(sid string) (OcInfo, bool)
	Messages(sid string) [][]byte // in no set order
	Parts(mid string) [][]byte    // in order
}
