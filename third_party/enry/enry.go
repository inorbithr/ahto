// Package enry is go-enry v2.9.6's top-level package (github.com/go-enry/go-enry, Apache-2.0,
// see LICENSE), copied so its Naive Bayes classifier loads its tables on first use (ADR 0023).
//
// Upstream builds the classifier's two frequency maps, 240,000 entries and 16 MB, in a package
// variable, so every ahto command paid about 8 ms for them at start-up, also the ones that never
// classify a file. Here the tables are frequencies.bin, decoded once when GetLanguagesByClassifier
// first runs. Everything else is upstream's code, and the data and regex packages are still
// upstream's. frequencies_test.go checks the file against upstream's maps and rewrites it with -update.
package enry

import "github.com/go-enry/go-enry/v2/data"

// Type represent language's type. Either data, programming, markup, prose, or unknown.
type Type int

// Type's values.
const (
	Unknown     Type = Type(data.TypeUnknown)
	Data             = Type(data.TypeData)
	Programming      = Type(data.TypeProgramming)
	Markup           = Type(data.TypeMarkup)
	Prose            = Type(data.TypeProse)
)
