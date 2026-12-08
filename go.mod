module session-handoff

go 1.24

require github.com/nwverse/persona/sdk/go v0.0.0

// The Persona Go SDK is vendored under ./sdk/go (the way `personad extension new` lays it out), so the extension builds
// with no network and without touching Persona Core.
replace github.com/nwverse/persona/sdk/go => ./sdk/go
