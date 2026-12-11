package codex

import (
	"errors"
	"time"
)

// Issuer is where Codex's device sign-in is; a var so tests can point
// it elsewhere.
var Issuer = "https://auth.openai.com"

// CodexDeviceSite is the "site" of a ChatGPT sign-in by device code
// (StartSignInWith): the window asks for it when it is opened from
// another computer.
const CodexDeviceSite = "device"

// DeviceWait is how long Codex keeps a device code: 15 minutes.
var DeviceWait = 15 * time.Minute

// DevicePollMisses is how many failed polls in a row end the sign-in.
var DevicePollMisses = 5

// ErrCodexDeviceOff is the vendor turning device codes away for Codex's client.
var ErrCodexDeviceOff = errors.New("ChatGPT doesn't take a device code for this sign-in now; use the browser sign-in")
