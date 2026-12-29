package cert

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// cloudflare is a minimal client for the DNS records of the Cloudflare API
type cloudflare struct {
	token   string
	baseURL string
	client  *http.Client
}

func newCloudflare(token string) *cloudflare {
	baseURL := "https://api.cloudflare.com/client/v4"
	if u := os.Getenv("CLOUDFLARE_API_URL"); u != "" { // for tests
		baseURL = u
	}
	return &cloudflare{token: token, baseURL: baseURL, client: &http.Client{Timeout: 30 * time.Second}}
}

func (c *cloudflare) addTXT(ctx context.Context, name, value string) (func(context.Context) error, error) {
	zoneID, err := c.findZone(ctx, name)
	if err != nil {
		return nil, err
	}
	var record struct {
		ID string `json:"id"`
	}
	records := "/zones/" + zoneID + "/dns_records"
	err = c.do(ctx, http.MethodPost, records, map[string]any{"type": "TXT", "name": name, "content": value, "ttl": 60}, &record)
	if err != nil {
		return nil, fmt.Errorf("create Cloudflare DNS record: %w", err)
	}
	return func(ctx context.Context) error {
		return c.do(ctx, http.MethodDelete, records+"/"+record.ID, nil, nil)
	}, nil
}

// findZone returns the ID of the zone which name belongs to
func (c *cloudflare) findZone(ctx context.Context, name string) (string, error) {
	for zone := name; strings.Contains(zone, "."); _, zone, _ = strings.Cut(zone, ".") {
		var zones []struct {
			ID string `json:"id"`
		}
		if err := c.do(ctx, http.MethodGet, "/zones?name="+url.QueryEscape(zone), nil, &zones); err != nil {
			return "", fmt.Errorf("find Cloudflare zone: %w", err)
		}
		if len(zones) > 0 {
			return zones[0].ID, nil
		}
	}
	return "", fmt.Errorf("no Cloudflare zone for %s, the API token needs the permissions Zone:Read and DNS:Edit for it", name)
}

func (c *cloudflare) do(ctx context.Context, method, path string, body, result any) error {
	var reqBody bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&reqBody).Encode(body); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, &reqBody)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	var envelope struct {
		Success bool            `json:"success"`
		Result  json.RawMessage `json:"result"`
		Errors  []struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		return fmt.Errorf("%s: %w", resp.Status, err)
	}
	if !envelope.Success {
		errs := []error{errors.New(resp.Status)}
		for _, e := range envelope.Errors {
			errs = append(errs, fmt.Errorf("%s (%d)", e.Message, e.Code))
		}
		return errors.Join(errs...)
	}
	if result == nil {
		return nil
	}
	return json.Unmarshal(envelope.Result, result)
}
