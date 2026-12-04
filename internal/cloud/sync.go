package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/ekko-cheung/cv-programer/internal/history"
)

type Report struct {
	Uploaded, Downloaded, Deleted, Skipped int
}

type Status struct {
	At     time.Time
	Error  string
	Report Report
}

type bucket struct {
	client       *s3.Client
	name, prefix string
}

func open(config history.S3Config, secret string) (bucket, error) {
	name := strings.TrimSpace(config.Bucket)
	accessKey := strings.TrimSpace(config.AccessKey)
	if name == "" {
		return bucket{}, errors.New("bucket is required")
	}
	if accessKey == "" || secret == "" {
		return bucket{}, errors.New("access key and secret key are required")
	}
	region := strings.TrimSpace(config.Region)
	if region == "" {
		region = "us-east-1"
	}
	endpoint := strings.TrimRight(strings.TrimSpace(config.Endpoint), "/")
	if endpoint != "" {
		parsed, err := url.Parse(endpoint)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
			return bucket{}, errors.New("enter a valid HTTP or HTTPS S3 endpoint")
		}
	}
	client := s3.New(s3.Options{
		Region:                     region,
		Credentials:                credentials.NewStaticCredentialsProvider(accessKey, secret, ""),
		UsePathStyle:               config.PathStyle,
		BaseEndpoint:               nilIfEmpty(endpoint),
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	})
	prefix := strings.Trim(strings.TrimSpace(config.Prefix), "/")
	if prefix != "" {
		prefix += "/"
	}
	return bucket{client: client, name: name, prefix: prefix}, nil
}

func nilIfEmpty(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func (b bucket) put(ctx context.Context, key string, data []byte) (string, error) {
	result, err := b.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: &b.name, Key: aws.String(b.prefix + key), Body: bytes.NewReader(data),
	})
	if err != nil {
		return "", err
	}
	return strings.Trim(aws.ToString(result.ETag), "\""), nil
}

func (b bucket) get(ctx context.Context, key string, maxBytes int64) ([]byte, error) {
	result, err := b.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &b.name, Key: aws.String(b.prefix + key)})
	if err != nil {
		return nil, err
	}
	defer result.Body.Close()
	data, err := io.ReadAll(io.LimitReader(result.Body, maxBytes+1))
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("S3 object %q exceeds the download limit", key)
	}
	return data, err
}

func Test(ctx context.Context, config history.S3Config, secret string) error {
	b, err := open(config, secret)
	if err != nil {
		return err
	}
	key := fmt.Sprintf(".cv-programer-test-%d", time.Now().UnixNano())
	if _, err := b.put(ctx, key, []byte("ok")); err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, _ = b.client.DeleteObject(cleanup, &s3.DeleteObjectInput{Bucket: &b.name, Key: aws.String(b.prefix + key)})
	}()
	_, err = b.get(ctx, key, 1024)
	return err
}

func Run(ctx context.Context, store *history.Store, settings history.Settings, secret string) (Report, error) {
	b, err := open(settings.S3, secret)
	if err != nil {
		return Report{}, err
	}
	var report Report
	if err := b.push(ctx, store, settings.Sync, &report); err != nil {
		return report, err
	}
	err = b.pull(ctx, store, &report)
	return report, err
}

func (b bucket) push(ctx context.Context, store *history.Store, settings history.SyncConfig, report *Report) error {
	deletes, err := store.PendingDeletes()
	if err != nil {
		return err
	}
	for _, id := range deletes {
		body, err := json.Marshal(history.Upload{UUID: id, Deleted: true})
		if err != nil {
			return err
		}
		etag, err := b.put(ctx, itemKey(id), body)
		if err != nil {
			return err
		}
		if err := store.CompleteDelete(id, etag); err != nil {
			return err
		}
		report.Deleted++
	}
	items, err := store.PendingUploads(settings.Categories)
	if err != nil {
		return err
	}
	maxBytes := int64(settings.MaxBlobMB) << 20
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := b.upload(ctx, store, item, maxBytes, report); err != nil {
			return err
		}
	}
	return nil
}

func (b bucket) upload(ctx context.Context, store *history.Store, item history.Upload, maxBytes int64, report *Report) error {
	finish, err := store.BeginUpload(item)
	if err != nil || finish == nil {
		return err
	}
	defer finish()
	var blob []byte
	if item.Kind == "image" {
		blob, err = store.ReadBlob(item.Hash, maxBytes)
	}
	if err != nil || int64(len(item.Content)) > maxBytes {
		if err := store.MarkUploaded(item, 2, ""); err != nil {
			return err
		}
		report.Skipped++
		return nil
	}
	if blob != nil {
		if _, err := b.put(ctx, blobKey(item.Hash), blob); err != nil {
			return err
		}
	}
	body, err := json.Marshal(item)
	if err != nil {
		return err
	}
	etag, err := b.put(ctx, itemKey(item.UUID), body)
	if err != nil {
		return err
	}
	if err := store.MarkUploaded(item, 1, etag); err != nil {
		return err
	}
	report.Uploaded++
	return nil
}

func (b bucket) pull(ctx context.Context, store *history.Store, report *Report) error {
	prefix := b.prefix + "items/"
	pages := s3.NewListObjectsV2Paginator(b.client, &s3.ListObjectsV2Input{Bucket: &b.name, Prefix: &prefix})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return err
		}
		for _, object := range page.Contents {
			relative, ok := strings.CutPrefix(aws.ToString(object.Key), prefix)
			id, jsonFile := strings.CutSuffix(relative, ".json")
			if !ok || !jsonFile || !validID(id) {
				continue
			}
			etag := strings.Trim(aws.ToString(object.ETag), "\"")
			if err := b.pullItem(ctx, store, id, etag, report); err != nil {
				return err
			}
		}
	}
	return nil
}

func (b bucket) pullItem(ctx context.Context, store *history.Store, id, etag string, report *Report) error {
	seen, err := store.Seen(id, etag)
	if err != nil || seen {
		return err
	}
	body, err := b.get(ctx, itemKey(id), 8<<20)
	if err != nil {
		return err
	}
	var item history.Upload
	if json.Unmarshal(body, &item) != nil {
		return nil
	}
	item.UUID = id
	switch {
	case item.Deleted:
		deleted, err := store.DeleteRemote(id)
		if err != nil {
			return err
		}
		if deleted {
			report.Deleted++
		}
	case item.Kind == "text" || item.Kind == "image":
		if !slices.Contains(history.SyncCategories[:], item.Category) {
			item.Category = "text"
		}
		var image []byte
		if item.Kind == "image" {
			if !history.ValidHash(item.Hash) {
				return store.SetSeen(id, etag)
			}
			image, err = b.get(ctx, blobKey(item.Hash), 100<<20)
			if err != nil {
				return err
			}
		}
		inserted, err := store.InsertRemote(item, image)
		if err != nil {
			return err
		}
		if inserted {
			report.Downloaded++
		}
	}
	return store.SetSeen(id, etag)
}

func itemKey(id string) string { return "items/" + id + ".json" }

func blobKey(hash string) string { return "blobs/" + hash + ".png" }

func validID(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for _, char := range id {
		if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '-') {
			return false
		}
	}
	return true
}
