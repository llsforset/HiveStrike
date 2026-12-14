// Package targets holds the seven offline track targets. They are plain
// standard-library Python programs so the rehearsal needs nothing but python3.
package targets

import "embed"

// FS contains web, source_audit, binary_pwn, social_sim, ai_agent, intranet
// and full_chain. Each directory has a meta.json for the fixture bench and the
// runnable target itself.
//
//go:embed web source_audit binary_pwn social_sim ai_agent intranet full_chain
var FS embed.FS
