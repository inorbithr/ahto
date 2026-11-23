package adapters

import (
	"fmt"
	"slices"
	"strings"
)

// ParquetCodecs are the Parquet compression codecs ahto writes with, by the names its
// config and flags take. The parquet adapter and DuckDB's COPY both write each of them;
// lz4 is the LZ4_RAW codec of the Parquet format, the one readers support today.
var ParquetCodecs = []string{"none", "snappy", "gzip", "zstd", "lz4"}

// CheckParquetCodec fails when name is not one of ParquetCodecs.
func CheckParquetCodec(name string) error {
	if slices.Contains(ParquetCodecs, name) {
		return nil
	}
	return fmt.Errorf("compression %q is not one of %s", name, strings.Join(ParquetCodecs, ", "))
}

// DuckDBCodec is the name DuckDB's COPY ... (COMPRESSION x) takes for a codec of
// ParquetCodecs.
func DuckDBCodec(name string) (string, error) {
	if err := CheckParquetCodec(name); err != nil {
		return "", err
	}
	switch name {
	case "none":
		return "uncompressed", nil
	case "lz4":
		return "lz4_raw", nil
	}
	return name, nil
}
