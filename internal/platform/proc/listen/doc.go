// Package listen finds the process listening on a port and its program:
// how the GUI finds the older magpie that keeps the gateway's port and
// quits it (On, Executable, RunsMagpie, listen.go and its per-system
// files), which program another process holds a port with, Tailscale
// among them (HolderOf, holder.go), and a port the system keeps for
// itself (PortReserved, reserved.go). Ending the process is proc's
// (Terminate, Kill).
package listen
