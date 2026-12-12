package store

import "time"

type AgAppUsage struct {
	ID     string    `json:"id"`
	Time   time.Time `json:"time"`
	Model  string    `json:"model"`
	Tokens Tokens    `json:"tokens"`
}
