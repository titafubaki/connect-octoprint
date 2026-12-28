module github.com/titafubaki/connect-octoprint

go 1.27.5

require github.com/prusa3d/prusa-connect/sdk v0.0.0

// The SDK has no published version yet. build.sh puts the one of the server
// release this module is built for in .core.
replace github.com/prusa3d/prusa-connect/sdk => ./.core/sdk
