package objstore

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"strings"
)

// MaxAbortDays is the most days an incomplete multipart upload may stay before a lifecycle
// rule counts as "a few days". R2 already aborts them after 7 days by default
// (developers.cloudflare.com/r2/buckets/object-lifecycles, read 2026-12-03); the rule in
// scripts/r2-lifecycle.json shortens that to 3.
const MaxAbortDays = 7

type lifecycleXML struct {
	Rules []struct {
		ID     string `xml:"ID"`
		Status string `xml:"Status"`
		Prefix string `xml:"Prefix"`
		Filter struct {
			Prefix string `xml:"Prefix"`
			And    struct {
				Prefix string `xml:"Prefix"`
			} `xml:"And"`
		} `xml:"Filter"`
		Abort struct {
			Days int `xml:"DaysAfterInitiation"`
		} `xml:"AbortIncompleteMultipartUpload"`
	} `xml:"Rule"`
}

// AbortRule reads the bucket's lifecycle configuration (GetBucketLifecycleConfiguration) and
// reports the days of the first enabled rule that covers every key (empty prefix) and aborts
// incomplete multipart uploads. days is 0 when there is none, including a bucket with no
// lifecycle configuration at all (S3 answers 404 NoSuchLifecycleConfiguration). Reading it
// needs a key that may read the bucket's settings, which the publisher's scoped credentials
// do not allow.
func (c *Client) AbortRule(ctx context.Context) (days int, err error) {
	if err := c.validate(); err != nil {
		return 0, err
	}
	status, body, err := c.call(ctx, http.MethodGet, "", query("lifecycle", ""), nil, nil)
	if err != nil {
		return 0, err
	}
	switch {
	case status == http.StatusNotFound:
		return 0, nil
	case status/100 != 2:
		return 0, refused("GET lifecycle", "", status, body)
	}
	var lc lifecycleXML
	if err := xml.Unmarshal(body, &lc); err != nil {
		return 0, fmt.Errorf("objstore: GET lifecycle: unreadable answer")
	}
	for _, r := range lc.Rules {
		prefix := r.Prefix + r.Filter.Prefix + r.Filter.And.Prefix
		if strings.EqualFold(r.Status, "Enabled") && r.Abort.Days > 0 && prefix == "" {
			return r.Abort.Days, nil
		}
	}
	return 0, nil
}
