package server

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/yetone/magpie/internal/gateway"
)

// healthcheck exits 0 while the gateway answers its info route as magpie:
// what the container's HEALTHCHECK runs every few seconds, so it reads no
// config beyond the address.
func healthcheck() error {
	base := gateway.ClientURL()
	c := &http.Client{Timeout: 3 * time.Second}
	res, err := c.Get(base + "/")
	if err != nil {
		return fmt.Errorf("no gateway at %s: %w", base, err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	if res.StatusCode != http.StatusOK || !bytes.Contains(b, []byte(`"magpie"`)) {
		return fmt.Errorf("%s answers %s, not as a magpie gateway", base, res.Status)
	}
	return nil
}
