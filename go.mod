module github.com/yetone/magpie

go 1.26.8

require (
	github.com/MoeForge/moejs v0.1.0
	github.com/clipperhouse/uax29/v2 v2.5.0
	github.com/coder/websocket v1.8.14
	github.com/dlclark/regexp2 v1.11.5
	github.com/fsnotify/fsnotify v1.9.0
	github.com/gen2brain/h265 v0.2.4
	github.com/google/uuid v1.6.0
	github.com/klauspost/compress v1.18.3
	github.com/pelletier/go-toml/v2 v2.2.4
	github.com/santhosh-tekuri/jsonschema/v6 v6.0.3
	github.com/tidwall/gjson v1.19.0
	github.com/tidwall/jsonc v0.3.3
	golang.org/x/crypto v0.53.0
	golang.org/x/image v0.43.0
	golang.org/x/net v0.56.0
	golang.org/x/sys v0.49.0
	golang.org/x/text v0.43.0
	gopkg.in/yaml.v3 v3.0.1
	modernc.org/libc v1.79.0
	modernc.org/sqlite v1.61.0
)

require (
	github.com/MoeForge/moego v0.1.0-alpha.1 // indirect
	github.com/clipperhouse/stringish v0.1.1 // indirect
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/ncruces/go-strftime v1.1.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	github.com/tidwall/match v1.1.1 // indirect
	github.com/tidwall/pretty v1.2.0 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.12.1 // indirect
)

replace github.com/santhosh-tekuri/jsonschema/v6 => ./third_party/jsonschema

replace gopkg.in/yaml.v3 => ./third_party/yaml.v3
