package provider

// PLUGIN-SERVED (see AGENTS.md): Devin ("devin") is a retired built-in
// subscription, served by its plugin alone,
// @magpie-community/opencode-devin-auth (provider.BuiltinRetired). Its
// sign-in, requests and usage are the plugin's; what is left here reads
// the accounts signed in to the built-in for the move onto the plugin
// (migrate_side.go), installs and runs the Devin CLI the plugin and the
// devin agent use, and shapes the models listed under "devin" (families,
// variants, contexts, images). A fix belongs in the plugin
// (github.com/magpie-community/plugins, packages/devin), with the mover's
// min raised in internal/provider/migrate_side.go.

// Which of Devin's models take images, as Devin tells its CLI: `devin models
// list` leaves it out, and models.dev doesn't know Devin's own ids (swe-2,
// gpt-6-1-sol), so agents were told a model that takes images doesn't and
// dropped them (#417). The CLI's picker reads GetCliModelConfigs, whose
// ClientModelConfig gives each model's supports_images.

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"runtime"
	"time"

	"github.com/yetone/magpie/internal/provider/devin"
)

// devinImagesAt is whether each of Devin's model ids takes images, for the
// account signed in in home ("" for the CLI's own); nil when Devin can't be
// asked. A var so tests can stand in for it.
var devinImagesAt = func(ctx context.Context, home string) map[string]bool {
	key, server, err := DevinAuthAt(home)
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	// the metadata the retired built-in's chats sent, which the
	// CLI's own requests carry: with the CLI's ide and extension names
	// alone Devin lists one model
	meta := devin.PB{}.Str(1, "devin-cli").Str(2, devin.UsageVersion).Str(3, key).Str(4, "en").
		Str(5, runtime.GOOS).Str(7, devin.UsageVersion).Str(12, "chisel").Str(28, "chisel")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server+devin.ModelConfigsRPC, bytes.NewReader(devin.PB{}.Bytes(1, meta)))
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/proto")
	req.Header.Set("Connect-Protocol-Version", "1")
	res, err := devin.ImagesClient.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if res.StatusCode != http.StatusOK {
		return nil
	}
	return devin.ParseModelConfigs(b)
}
