package advisory

import (
	"bufio"
	"compress/gzip"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/inorbithr/ahto/src/lake"
)

// readKEV reads CISA's catalog (cisa.gov/known-exploited-vulnerabilities-catalog, JSON
// schema 1.x). It reads the whole file before returning, so a bad file writes no row.
func readKEV(path string) ([]lake.KEVRow, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Version string `json:"catalogVersion"`
		Vulns   []struct {
			CVE        string   `json:"cveID"`
			Vendor     string   `json:"vendorProject"`
			Product    string   `json:"product"`
			Name       string   `json:"vulnerabilityName"`
			Added      string   `json:"dateAdded"`
			Desc       string   `json:"shortDescription"`
			Action     string   `json:"requiredAction"`
			Due        string   `json:"dueDate"`
			Ransomware string   `json:"knownRansomwareCampaignUse"`
			CWEs       []string `json:"cwes"`
		} `json:"vulnerabilities"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("kev: %w", err)
	}
	if len(doc.Vulns) == 0 {
		return nil, errors.New("kev: the catalog lists no vulnerabilities")
	}
	out := make([]lake.KEVRow, 0, len(doc.Vulns))
	for _, v := range doc.Vulns {
		out = append(out, lake.KEVRow{
			CVE: v.CVE, Vendor: v.Vendor, Product: v.Product, Name: v.Name, Description: v.Desc,
			RequiredAct: v.Action, DateAdded: v.Added, DueDate: v.Due, Ransomware: v.Ransomware,
			CWEs: strings.Join(v.CWEs, " "), CatalogVersion: doc.Version,
		})
	}
	return out, nil
}

// readEPSS reads FIRST's daily scores (first.org/epss/data_stats): a gzipped CSV whose
// first line is "#model_version:<v>,score_date:<RFC 3339>", then "cve,epss,percentile".
// It reads the whole file before returning, so a bad file writes no row.
func readEPSS(path string) ([]lake.EPSSRow, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("epss: %w", err)
	}
	br := bufio.NewReader(gz)
	var model, date string
	if first, _ := br.Peek(1); len(first) == 1 && first[0] == '#' {
		line, err := br.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("epss: %w", err)
		}
		for _, kv := range strings.Split(strings.TrimSpace(strings.TrimPrefix(line, "#")), ",") {
			k, v, _ := strings.Cut(kv, ":")
			switch k {
			case "model_version":
				model = v
			case "score_date":
				date, _, _ = strings.Cut(v, "T")
			}
		}
	}
	r := csv.NewReader(br)
	r.ReuseRecord = true
	head, err := r.Read()
	if err != nil || len(head) < 3 || head[0] != "cve" || head[1] != "epss" || head[2] != "percentile" {
		return nil, fmt.Errorf("epss: unexpected header %q (%w)", head, err)
	}
	out := make([]lake.EPSSRow, 0, 1<<18)
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("epss: %w", err)
		}
		e, err1 := strconv.ParseFloat(rec[1], 64)
		p, err2 := strconv.ParseFloat(rec[2], 64)
		if err1 != nil || err2 != nil {
			return nil, fmt.Errorf("epss: line %q: not numbers", strings.Join(rec, ","))
		}
		out = append(out, lake.EPSSRow{CVE: strings.Clone(rec[0]), EPSS: e, Percentile: p, ScoreDate: date, Model: model})
	}
	if len(out) == 0 {
		return nil, errors.New("epss: no scores")
	}
	return out, nil
}
