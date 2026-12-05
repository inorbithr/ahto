cd ~/w912-src
export MISE_TRUSTED_CONFIG_PATHS=$HOME/w912-src GOCACHE=$HOME/.cache/ahto-w912
go build -tags duckdb_arrow ./... && go test -tags duckdb_arrow ./src/debug ./src/nodestats ./cli 2>&1 | tail -15
golangci-lint run --build-tags=duckdb_arrow ./src/debug/... ./src/nodestats/... ./cli/... 2>&1 | tail -15
