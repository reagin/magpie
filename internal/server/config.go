package server

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/admin"
)

// The server is set up by the environment alone: where the gateway
// listens and how it is reached are the container's, set in
// .env (compose.yaml passes it in), never in settings.json (whose port and sharing switch
// the desktop app's window wrote are left aside).
//
//	MAGPIE_ADDR         where the gateway listens (defaultAddr)
//	MAGPIE_PUBLIC_URL   the address clients reach it at, behind a proxy
//	MAGPIE_TRUST_PROXY  1: the proxy's forwarding headers say who calls
//	MAGPIE_ALLOW_IPS    the addresses let in, comma-separated; every one unset
//	MAGPIE_TLS_CERT     a certificate and its key to serve HTTPS with,
//	MAGPIE_TLS_KEY      both or neither
//	MAGPIE_DRAIN        how long a SIGTERM waits for requests (defaultDrain)
//	MAGPIE_ADMIN_USER   the admin page's user, and its password: both
//	MAGPIE_ADMIN_PASSWORD  needed, the password 12 characters at least

// defaultAddr is where the gateway listens unless MAGPIE_ADDR says:
// every interface of the container.
const defaultAddr = "0.0.0.0:3000"

// configure checks the environment and fills in its defaults before
// anything reads it: a mistake in it stops the server with what is wrong,
// rather than serving somewhere the user didn't ask for.
func configure() error {
	addr := strings.TrimSpace(os.Getenv("MAGPIE_ADDR"))
	if addr == "" {
		addr = defaultAddr
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("MAGPIE_ADDR=%q: give a host and a port, as %s", addr, defaultAddr)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("MAGPIE_ADDR=%q: the port is from 1 to 65535", addr)
	}
	if err := os.Setenv("MAGPIE_ADDR", addr); err != nil {
		return err
	}
	if (os.Getenv("MAGPIE_TLS_CERT") == "") != (os.Getenv("MAGPIE_TLS_KEY") == "") {
		return fmt.Errorf("MAGPIE_TLS_CERT and MAGPIE_TLS_KEY go together: set both, or neither")
	}
	if _, err := drainGrace(); err != nil {
		return err
	}
	_, err = admin.CredentialsFromEnv()
	return err
}
