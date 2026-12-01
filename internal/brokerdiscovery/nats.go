package brokerdiscovery

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
)

// FetchNATS uses the full instance endpoint, which returns the address and
// credentials needed to connect to the provisioned NATS account.
func FetchNATS(ctx context.Context, raw string, options Options) (string, []byte, error) {
	target, client, err := prepare(raw, options)
	if err != nil {
		return "", nil, err
	}
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", nil, errors.New("invalid broker request")
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", nil, errors.New("broker discovery unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", nil, errors.New("broker rejected NATS discovery")
	}
	const limit = 16 << 10
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	var instance struct {
		URI         string `json:"uri"`
		Credentials string `json:"credentials"`
	}
	if err != nil || len(body) > limit || json.Unmarshal(body, &instance) != nil || instance.Credentials == "" {
		return "", nil, errors.New("invalid broker NATS response")
	}
	candidate, err := url.Parse(instance.URI)
	if err != nil || candidate.Hostname() == "" || candidate.User != nil || candidate.Path != "" || candidate.Fragment != "" || candidate.RawQuery != "" ||
		candidate.ForceQuery || candidate.Opaque != "" || (candidate.Scheme != "nats" && candidate.Scheme != "tls") {
		return "", nil, errors.New("invalid broker NATS URI")
	}
	return candidate.String(), []byte(instance.Credentials), nil
}
