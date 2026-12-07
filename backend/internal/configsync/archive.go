package configsync

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/scrypt"
)

type Version struct {
	ID     string    `json:"id"`
	Date   time.Time `json:"date"`
	Device string    `json:"device"`
	Kind   string    `json:"kind"`
}
type archive struct {
	Format  int      `json:"format"`
	Version Version  `json:"version"`
	Scope   []string `json:"scope"`
	Rows    snapshot `json:"rows"`
}

const timeLayout = "20060102T150405.000000000Z"

var filePattern = regexp.MustCompile(`^(manual|sync|local)_(\d{8}T\d{6}\.\d{9}Z)_([a-f0-9]{32})_([A-Za-z0-9_-]{1,120})\.bp$`)

func newVersion(typ, device string) Version {
	now := time.Now().UTC()
	name := typ + "_" + now.Format(timeLayout) + "_" + randomID() + "_" + base64.RawURLEncoding.EncodeToString([]byte(device)) + ".bp"
	return Version{name, now, device, typ}
}
func parseVersion(id string) (Version, bool) {
	m := filePattern.FindStringSubmatch(id)
	if m == nil {
		return Version{}, false
	}
	t, e := time.Parse(timeLayout, m[2])
	dev, d := base64.RawURLEncoding.DecodeString(m[4])
	return Version{id, t, string(dev), m[1]}, e == nil && d == nil
}

const magic = "BerthPort\x01"

func aead(pass string, salt []byte) (cipher.AEAD, error) {
	key, e := scrypt.Key([]byte(pass), salt, 32768, 8, 1, 32)
	if e != nil {
		return nil, e
	}
	block, e := aes.NewCipher(key)
	if e != nil {
		return nil, e
	}
	return cipher.NewGCM(block)
}
func seal(a archive, pass string) ([]byte, error) {
	if err := validate(a.Rows); err != nil {
		return nil, err
	}
	plain, e := json.Marshal(a)
	if e != nil {
		return nil, e
	}
	if len(plain) > maxBlob-128 {
		return nil, errors.New("配置快照过大")
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	c, e := aead(pass, salt)
	if e != nil {
		return nil, e
	}
	nonce := make([]byte, c.NonceSize())
	rand.Read(nonce)
	out := append([]byte(magic), salt...)
	out = append(out, nonce...)
	return c.Seal(out, nonce, plain, []byte(magic)), nil
}
func openArchive(data []byte, pass string) (archive, error) {
	var a archive
	n := len(magic)
	if len(data) < n+16+12+16 || len(data) > maxBlob || string(data[:n]) != magic {
		return a, errors.New("无法识别的备份格式")
	}
	c, e := aead(pass, data[n:n+16])
	if e != nil {
		return a, e
	}
	plain, e := c.Open(nil, data[n+16:n+28], data[n+28:], []byte(magic))
	if e != nil {
		return a, errors.New("解密失败，请检查备份口令或文件完整性")
	}
	if e = json.Unmarshal(plain, &a); e != nil || a.Format != 1 {
		return a, errors.New("备份格式损坏或版本过新")
	}
	if v, ok := parseVersion(a.Version.ID); !ok || v.Kind != a.Version.Kind || v.Device != a.Version.Device || !v.Date.Equal(a.Version.Date) {
		return a, errors.New("无效的备份版本")
	}
	if e = validate(a.Rows); e != nil {
		return a, e
	}
	return a, nil
}
func scoped(s snapshot, scope []string) snapshot {
	out := snapshot{}
	for k, r := range s {
		if kind(k) == "pref" && !includesScope(scope, preferenceKeys[strings.TrimPrefix(k, "pref/")]) {
			continue
		}
		out[k] = r
	}
	return out
}
