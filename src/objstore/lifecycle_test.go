package objstore_test

import (
	"context"
	"testing"
)

const abortRule = `<LifecycleConfiguration><Rule><ID>abort</ID><Status>Enabled</Status><Filter><Prefix></Prefix></Filter>` +
	`<AbortIncompleteMultipartUpload><DaysAfterInitiation>3</DaysAfterInitiation></AbortIncompleteMultipartUpload></Rule></LifecycleConfiguration>`

func TestAbortRule(t *testing.T) {
	f, c := rig(t)
	for _, tc := range []struct {
		name, xml string
		days      int
	}{
		{"none configured", "", 0},
		{"rule present", abortRule, 3},
		{"legacy top-level prefix", `<LifecycleConfiguration><Rule><Status>Enabled</Status><Prefix></Prefix><AbortIncompleteMultipartUpload><DaysAfterInitiation>2</DaysAfterInitiation></AbortIncompleteMultipartUpload></Rule></LifecycleConfiguration>`, 2},
		{"disabled", `<LifecycleConfiguration><Rule><Status>Disabled</Status><Filter><Prefix></Prefix></Filter><AbortIncompleteMultipartUpload><DaysAfterInitiation>3</DaysAfterInitiation></AbortIncompleteMultipartUpload></Rule></LifecycleConfiguration>`, 0},
		{"narrow prefix", `<LifecycleConfiguration><Rule><Status>Enabled</Status><Filter><Prefix>objects/</Prefix></Filter><AbortIncompleteMultipartUpload><DaysAfterInitiation>3</DaysAfterInitiation></AbortIncompleteMultipartUpload></Rule></LifecycleConfiguration>`, 0},
		{"other rule only", `<LifecycleConfiguration><Rule><Status>Enabled</Status><Filter><Prefix></Prefix></Filter><Expiration><Days>30</Days></Expiration></Rule></LifecycleConfiguration>`, 0},
	} {
		f.SetLifecycle(tc.xml)
		got, err := c.AbortRule(context.Background())
		if err != nil || got != tc.days {
			t.Errorf("%s: days = %d, err = %v; want %d", tc.name, got, err, tc.days)
		}
	}
}
