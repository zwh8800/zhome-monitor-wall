package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Prometheus is a tiny instant-query client. The dashboard only needs
// /api/v1/query; all calculations live in snapshot.go.
type Prometheus struct {
	endpoint string
	source   string
	client   *http.Client
}

// Sample is one element of a Prometheus instant-vector result.
type Sample struct {
	Metric map[string]string
	Value  float64
}

func NewPrometheus(raw string) (*Prometheus, error) {
	base, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || base.Host == "" || (base.Scheme != "http" && base.Scheme != "https") {
		return nil, fmt.Errorf("invalid Prometheus URL %q", raw)
	}
	base.Path = strings.TrimRight(base.Path, "/") + "/api/v1/query"
	base.RawQuery = ""
	base.Fragment = ""
	return &Prometheus{
		endpoint: base.String(),
		source:   "Prometheus @ " + base.Host,
		client:   &http.Client{Timeout: 20 * time.Second},
	}, nil
}

func (p *Prometheus) Query(ctx context.Context, expr string) ([]Sample, error) {
	form := url.Values{"query": {expr}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("query Prometheus: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, fmt.Errorf("read Prometheus response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(body))
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return nil, fmt.Errorf("Prometheus HTTP %d: %s", resp.StatusCode, msg)
	}

	var payload struct {
		Status    string `json:"status"`
		ErrorType string `json:"errorType"`
		Error     string `json:"error"`
		Data      struct {
			Result []struct {
				Metric map[string]string  `json:"metric"`
				Value  [2]json.RawMessage `json:"value"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode Prometheus response: %w", err)
	}
	if payload.Status != "success" {
		if payload.Error != "" {
			return nil, fmt.Errorf("Prometheus query failed: %s: %s", payload.ErrorType, payload.Error)
		}
		return nil, fmt.Errorf("Prometheus query returned status %q", payload.Status)
	}

	out := make([]Sample, 0, len(payload.Data.Result))
	for _, row := range payload.Data.Result {
		value, err := parsePromValue(row.Value[1])
		if err != nil {
			return nil, fmt.Errorf("parse Prometheus value for %v: %w", row.Metric, err)
		}
		// PromQL can legitimately return NaN/Inf (for example, a missing
		// denominator). Drop those points instead of failing JSON encoding.
		if math.IsNaN(value) || math.IsInf(value, 0) {
			continue
		}
		out = append(out, Sample{Metric: row.Metric, Value: value})
	}
	return out, nil
}

func parsePromValue(raw json.RawMessage) (float64, error) {
	text := strings.TrimSpace(string(raw))
	if strings.HasPrefix(text, `"`) {
		var decoded string
		if err := json.Unmarshal(raw, &decoded); err != nil {
			return 0, err
		}
		text = decoded
	}
	if text == "" {
		return 0, fmt.Errorf("empty sample value")
	}
	return strconv.ParseFloat(text, 64)
}
