// Package wsl says whether magpie may start wsl.exe: Settings' Detect
// agents in WSL, the distros Windows' registry lists, and the mark a
// wsl.exe run leaves when it says WSL must be installed or updated
// (wsl.go). Every command proc makes passes Refuse; running something
// inside a distro is wslrun's.
package wsl
