package rig

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type xmlrpcClient struct {
	url    string
	client *http.Client
	ptt    bool
}

func newXMLRPC(url string) *xmlrpcClient {
	return &xmlrpcClient{
		url: url,
		client: &http.Client{
			Timeout: 2 * time.Second,
		},
	}
}

func (c *xmlrpcClient) Name() string { return "xmlrpc" }

func (c *xmlrpcClient) Close() error { return nil }

func (c *xmlrpcClient) SetPTT(on bool) error {
	v := 0
	if on {
		v = 1
	}
	_, err := c.call("rig.set_ptt", v)
	if err == nil {
		c.ptt = on
	}
	return err
}

func (c *xmlrpcClient) GetPTT() (bool, error) {
	s, err := c.call("rig.get_ptt")
	if err != nil {
		return c.ptt, err
	}
	s = strings.TrimSpace(s)
	return s == "1" || strings.EqualFold(s, "true"), nil
}

func (c *xmlrpcClient) GetVFO() (string, error) {
	return c.call("rig.get_vfo")
}

func (c *xmlrpcClient) GetMode() (string, error) {
	return c.call("rig.get_mode")
}

func (c *xmlrpcClient) call(method string, args ...int) (string, error) {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0"?><methodCall><methodName>`)
	b.WriteString(method)
	b.WriteString(`</methodName><params>`)
	for _, a := range args {
		b.WriteString(`<param><value><i4>`)
		b.WriteString(strconv.Itoa(a))
		b.WriteString(`</i4></value></param>`)
	}
	b.WriteString(`</params></methodCall>`)
	req, err := http.NewRequest(http.MethodPost, c.url, bytes.NewBufferString(b.String()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "text/xml")
	resp, err := c.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("xmlrpc HTTP %d", resp.StatusCode)
	}
	return parseXMLRPCValue(body)
}

type xmlrpcResponse struct {
	Params []struct {
		Value struct {
			Inner string `xml:",innerxml"`
		} `xml:"value"`
	} `xml:"params>param"`
	Fault *struct {
		Value struct {
			Inner string `xml:",innerxml"`
		} `xml:"value"`
	} `xml:"fault"`
}

func parseXMLRPCValue(body []byte) (string, error) {
	var r xmlrpcResponse
	if err := xml.Unmarshal(body, &r); err != nil {
		return "", err
	}
	if r.Fault != nil {
		return "", fmt.Errorf("xmlrpc fault: %s", strings.TrimSpace(r.Fault.Value.Inner))
	}
	if len(r.Params) == 0 {
		return "", nil
	}
	inner := r.Params[0].Value.Inner
	inner = strings.TrimSpace(inner)
	// Strip a single type tag such as <i4>1</i4> or <string>USB</string>.
	if strings.HasPrefix(inner, "<") {
		start := strings.Index(inner, ">")
		end := strings.LastIndex(inner, "<")
		if start >= 0 && end > start {
			inner = inner[start+1 : end]
		}
	}
	return strings.TrimSpace(inner), nil
}
