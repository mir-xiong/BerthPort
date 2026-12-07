package configsync

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

const maxBlob = 48 << 20

var errMissing = errors.New("远端文件不存在")
var errChanged = errors.New("远端版本已变化，请重新比较")

// Storage stores opaque encrypted objects. expected is empty for exclusive creation,
// or the revision returned by Read for compare-and-swap publication.
type Storage interface {
	Read(context.Context, string) ([]byte, string, error)
	Write(context.Context, string, []byte, string) error
	// WriteUnconditional replaces an object without a server-side compare-and-swap check.
	WriteUnconditional(context.Context, string, []byte) error
	// WriteNew saves a freshly allocated random backup name on storage without CAS.
	WriteNew(context.Context, string, []byte) error
	List(context.Context) ([]string, error)
	Delete(context.Context, string) error
	Probe(context.Context) (bool, error)
}

func openStorage(c Config) (Storage, error) {
	switch c.Provider {
	case "webdav":
		return newDAV(c)
	default:
		return nil, errors.New("不支持的存储方式")
	}
}

type webDAV struct {
	client                    *http.Client
	base                      *url.URL
	directory, user, password string
}

func newDAV(c Config) (Storage, error) {
	u, e := url.Parse(c.URL)
	if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("请填写 WebDAV HTTP(S) 服务地址，使用独立的账号和密码字段")
	}
	for _, p := range strings.Split(c.Directory, "/") {
		if p == "." || p == ".." {
			return nil, errors.New("目录不能包含相对路径")
		}
	}
	return &webDAV{&http.Client{Timeout: 35 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, u, strings.Trim(c.Directory, "/"), c.User, c.Password}, nil
}

type davError struct {
	method string
	code   int
}

func (e *davError) Error() string { return fmt.Sprintf("WebDAV %s 返回 HTTP %d", e.method, e.code) }

func (d *webDAV) request(ctx context.Context, method string, u *url.URL, data []byte, h map[string]string) ([]byte, http.Header, int, error) {
	req, e := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(data))
	if e != nil {
		return nil, nil, 0, errors.New("无效的存储请求")
	}
	if d.user != "" || d.password != "" {
		req.SetBasicAuth(d.user, d.password)
	}
	for k, v := range h {
		req.Header.Set(k, v)
	}
	resp, e := d.client.Do(req)
	if e != nil {
		return nil, nil, 0, errors.New("WebDAV 连接失败，请检查网络、地址或证书")
	}
	defer resp.Body.Close()
	code := resp.StatusCode
	if code == 404 {
		return nil, nil, code, errMissing
	}
	if code == 412 {
		return nil, nil, code, errChanged
	}
	if code < 200 || code >= 300 {
		return nil, nil, code, &davError{method, code}
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, maxBlob+1))
	if len(b) > maxBlob {
		return nil, nil, code, errors.New("备份超过大小限制")
	}
	return b, resp.Header, code, e
}
func (d *webDAV) file(key string) *url.URL { return d.base.JoinPath(d.directory, key) }
func (d *webDAV) Read(ctx context.Context, key string) ([]byte, string, error) {
	b, h, _, e := d.request(ctx, "GET", d.file(key), nil, nil)
	rev := h.Get("ETag")
	if !strongRevision(rev) {
		rev = ""
	}
	return b, rev, e
}
func (d *webDAV) Write(ctx context.Context, key string, b []byte, expected string) error {
	h := map[string]string{"Content-Type": "application/octet-stream"}
	if expected == "" {
		h["If-None-Match"] = "*"
	} else {
		h["If-Match"] = expected
	}
	_, _, _, e := d.request(ctx, "PUT", d.file(key), b, h)
	return e
}
func (d *webDAV) WriteUnconditional(ctx context.Context, key string, b []byte) error {
	_, _, _, e := d.request(ctx, "PUT", d.file(key), b, map[string]string{"Content-Type": "application/octet-stream"})
	return e
}
func (d *webDAV) WriteNew(ctx context.Context, key string, b []byte) error {
	_, _, _, err := d.request(ctx, "PUT", d.file(key), b, map[string]string{"Content-Type": "application/octet-stream"})
	return err
}
func (d *webDAV) Delete(ctx context.Context, key string) error {
	_, _, _, e := d.request(ctx, "DELETE", d.file(key), nil, nil)
	return e
}
func (d *webDAV) List(ctx context.Context) ([]string, error) {
	u := d.file("")
	u.Path = strings.TrimSuffix(u.Path, "/") + "/"
	b, _, _, e := d.request(ctx, "PROPFIND", u, []byte(`<d:propfind xmlns:d="DAV:"><d:prop><d:resourcetype/></d:prop></d:propfind>`), map[string]string{"Depth": "1", "Content-Type": "application/xml"})
	if e != nil {
		return nil, e
	}
	var listing struct {
		Entries []struct {
			Href string `xml:"href"`
		} `xml:"response"`
	}
	if e = xml.Unmarshal(b, &listing); e != nil {
		return nil, errors.New("无法解析 WebDAV 目录")
	}
	var keys []string
	for _, entry := range listing.Entries {
		v, e := url.Parse(entry.Href)
		if e == nil && !strings.HasSuffix(v.Path, "/") {
			keys = append(keys, path.Base(v.Path))
		}
	}
	return keys, nil
}
func strongRevision(v string) bool { return len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' }
func (d *webDAV) Probe(ctx context.Context) (conditional bool, err error) {
	u := d.base
	for _, part := range strings.Split(d.directory, "/") {
		if part == "" {
			continue
		}
		u = u.JoinPath(part)
		_, _, code, e := d.request(ctx, "MKCOL", u, nil, nil)
		if e != nil && code != 405 && code != 301 && code != 403 {
			return false, e
		}
	}
	if _, e := d.List(ctx); e != nil {
		return false, e
	}
	id := "probe-" + randomID()
	if e := d.WriteNew(ctx, id, []byte("a")); e != nil {
		return false, e
	}
	defer func() {
		var failure *davError
		if errors.As(err, &failure) && (failure.code == 400 || failure.code == 405 || failure.code == 501) {
			conditional = false
			err = nil
		}
		if cleanup := d.Delete(ctx, id); err == nil && cleanup != nil && !errors.Is(cleanup, errMissing) {
			err = fmt.Errorf("无法清理连接测试文件：%w", cleanup)
		}
	}()
	_, rev, e := d.Read(ctx, id)
	if e != nil {
		return false, e
	}
	if !strongRevision(rev) {
		return false, nil
	}
	if e = d.Write(ctx, id, []byte("b"), ""); !errors.Is(e, errChanged) {
		return false, e
	}
	if e = d.Write(ctx, id, []byte("b"), `"invalid-revision"`); !errors.Is(e, errChanged) {
		return false, e
	}
	if err := d.Write(ctx, id, []byte("b"), rev); err != nil {
		return false, err
	}
	b, next, err := d.Read(ctx, id)
	if err != nil {
		return false, err
	}
	if !bytes.Equal(b, []byte("b")) || next == rev || !strongRevision(next) {
		return false, nil
	}
	err = d.Write(ctx, id, []byte("c"), rev)
	if errors.Is(err, errChanged) {
		return true, nil
	}
	return false, err
}
