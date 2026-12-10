package gateway

import "net"

// ListenTCP is net.Listen; tests have it fail as a port that is taken does.
var ListenTCP = net.Listen

// Listen listens on addr.
func Listen(addr string) (net.Listener, error) { return ListenTCP("tcp", addr) }
