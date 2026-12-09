package objstore

import "context"

// CreateUploadForTest and SendPartForTest let the tests send a part with any Content-MD5.
func (c *Client) CreateUploadForTest(ctx context.Context, key string) (string, error) {
	return c.createUpload(ctx, key, PutOptions{})
}

func (c *Client) SendPartForTest(ctx context.Context, key, id string, n int, chunk []byte, contentMD5 string) (string, error) {
	return c.sendPart(ctx, key, id, n, chunk, contentMD5)
}
