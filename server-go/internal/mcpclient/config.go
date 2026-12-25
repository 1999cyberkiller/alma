package mcpclient

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// ConfigPath is ~/.config/astra-app/mcp.json (MCPClientManager.configPath).
func ConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	return filepath.Join(home, ".config", "astra-app", "mcp.json")
}

// ErrConfigShape marks a config file this port does not read the way Node
// does (unparseable, a BOM, mcpServers not a plain object): the caller
// defers to Node, whose readConfig decides.
var ErrConfigShape = errors.New("mcpclient: config file shape")

// configMu serializes the read-modify-write of mcp.json inside this
// process (Node does it synchronously on one thread).
var configMu sync.Mutex

// LockConfig holds the config file for a read-modify-write.
func LockConfig() func() {
	configMu.Lock()
	return configMu.Unlock
}

// ReadConfig is readConfig(): the parsed file, or {mcpServers: {}} when
// there is none. The returned object's "mcpServers" is a plain object.
func ReadConfig(path string) (*jsonx.Object, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		c := jsonx.NewObject()
		c.Set("mcpServers", jsonx.NewObject())
		return c, nil
	}
	if err != nil {
		return nil, ErrConfigShape // Node logs and uses an empty config
	}
	v, err := jsonx.Parse(data)
	if err != nil {
		return nil, ErrConfigShape
	}
	c, ok := jsonx.AsObject(v)
	if !ok {
		return nil, ErrConfigShape
	}
	if _, ok := jsonx.AsObject(c.Val("mcpServers")); !ok {
		return nil, ErrConfigShape
	}
	return c, nil
}

// SaveConfig is saveConfig(): mkdir -p, then JSON.stringify(config, null, 2)
// with no trailing newline.
func SaveConfig(path string, config *jsonx.Object) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, Indent(config), 0o644)
}

// Indent is JSON.stringify(v, null, 2).
func Indent(v any) []byte {
	var b bytes.Buffer
	writeIndent(&b, v, "")
	return b.Bytes()
}

func writeIndent(b *bytes.Buffer, v any, indent string) {
	switch x := v.(type) {
	case *jsonx.Object:
		if x == nil {
			b.WriteString("null")
			return
		}
		keys := x.Keys()
		if len(keys) == 0 {
			b.WriteString("{}")
			return
		}
		inner := indent + "  "
		b.WriteString("{\n")
		for i, k := range keys {
			if i > 0 {
				b.WriteString(",\n")
			}
			b.WriteString(inner)
			b.Write(jsonx.Marshal(k))
			b.WriteString(": ")
			writeIndent(b, x.Val(k), inner)
		}
		b.WriteString("\n" + indent + "}")
	case []any:
		if len(x) == 0 {
			b.WriteString("[]")
			return
		}
		inner := indent + "  "
		b.WriteString("[\n")
		for i, e := range x {
			if i > 0 {
				b.WriteString(",\n")
			}
			b.WriteString(inner)
			writeIndent(b, e, inner)
		}
		b.WriteString("\n" + indent + "]")
	default:
		b.Write(jsonx.Marshal(x))
	}
}
