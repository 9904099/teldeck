package fnosapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

const defaultSocket = "/var/run/trim_open_gateway_apiscope.socket"

type Client struct {
	SocketPath string
	Token      func() string
}

type response struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

func (c Client) SharedAccessibleFolders(ctx context.Context) ([]string, error) {
	token := ""
	if c.Token != nil {
		token = c.Token()
	} else {
		token = os.Getenv("TRIM_API_TOKEN")
	}
	if token == "" {
		return nil, fmt.Errorf("fnOS API token is unavailable")
	}
	socket := c.SocketPath
	if socket == "" {
		socket = defaultSocket
	}
	requestID, err := randomID()
	if err != nil {
		return nil, err
	}
	appName := strings.TrimSpace(os.Getenv("TRIM_APPNAME"))
	if appName == "" {
		appName = "teldeck"
	}
	payload, err := json.Marshal(map[string]any{
		"reqId":   requestID,
		"req":     "trim.file.getSharedAccessibleFolders",
		"appName": appName,
		"data":    map[string]any{},
	})
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", socket)
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 8 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://fnos/api/v1/trimapp", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fnOS API request failed: %w", err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("fnOS API HTTP status %d", res.StatusCode)
	}
	var envelope response
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("fnOS API returned invalid JSON")
	}
	if envelope.Code != 0 {
		return nil, fmt.Errorf("fnOS API rejected request: code %d", envelope.Code)
	}
	var data struct {
		Paths []string `json:"paths"`
	}
	if err := json.Unmarshal(envelope.Data, &data); err != nil {
		return nil, fmt.Errorf("fnOS API returned invalid folder data")
	}
	return data.Paths, nil
}

func randomID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(value[:]), nil
}
