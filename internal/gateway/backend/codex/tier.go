package codex

// TierNative are the service_tier values the ChatGPT backend takes on
// its native route: omitted (standard), "priority" (Fast), and "ultrafast".
// A client's own word for a tier that lane refuses — such as "flex", an
// OpenAI API billing tier — is stripped, matching provider.codexBody on
// /v1/responses, so the backend does not 400 every turn of the thread (#7793).
var TierNative = map[string]bool{"priority": true, "ultrafast": true}
