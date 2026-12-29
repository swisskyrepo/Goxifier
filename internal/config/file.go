package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/BurntSushi/toml"

	"goxifier/internal/publicip"
)

// FileName is the configuration Goxifier reads and writes.
const FileName = "config.toml"

// Dir returns the directory the configuration lives in.
//
// It sits beside the executable, so a copied folder carries its settings with
// it and the file is easy to find and hand edit. Goxifier needs administrator
// rights to load the driver, so that directory is normally writable. When it
// is not, which is what happens under Program Files with UAC virtualisation
// off, the per-user directory is used instead rather than failing every save.
func Dir() (string, error) {
	if dir := exeDir(); dir != "" && exeDirWritable(dir) {
		return dir, nil
	}
	return userDir()
}

// exeDirWritable caches the probe. The answer cannot change while the process
// runs, and Dir is called often enough that creating a file each time would be
// wasteful and would keep waking the antivirus.
var exeDirWritable = func() func(string) bool {
	var once sync.Once
	var ok bool
	return func(dir string) bool {
		once.Do(func() { ok = writable(dir) })
		return ok
	}
}()

// userDir is the per-user fallback, created if needed.
func userDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "Goxifier")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

func exeDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Dir(exe)
}

// writable reports whether a file can be created in dir. Checking the
// permission bits is not enough on Windows, where the answer depends on the
// ACL and on whether the process is elevated, so it is tested by doing it.
func writable(dir string) bool {
	f, err := os.CreateTemp(dir, ".goxifier-write-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

// DefaultPath is the location of config.toml.
func DefaultPath() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, FileName), nil
}

// bom is the byte order mark Notepad and PowerShell's UTF-8 mode both prepend.
// The parser will not accept it.
var bom = []byte{0xEF, 0xBB, 0xBF}

// Load reads the configuration, writing out the defaults when there is no file
// yet.
func Load(path string) (*Config, error) {
	if path == "" {
		p, err := DefaultPath()
		if err != nil {
			return nil, err
		}
		path = p
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		c := Default()
		c.path = path
		return c, c.Save()
	}
	if err != nil {
		return nil, err
	}
	c := &Config{}
	if err := decode(data, path, c); err != nil {
		return nil, err
	}
	c.path = path
	c.normalize()
	return c, nil
}

func decode(data []byte, path string, c *Config) error {
	if err := toml.Unmarshal(bytes.TrimPrefix(data, bom), c); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	return nil
}

// normalize repairs a document that was hand edited or only partly filled in.
// The file is meant to be readable and editable, so every field it can do
// without is given a working value here rather than being rejected.
//
// There are no schema migrations to apply: this is the first release, so no
// file written by an earlier one exists. Version is stamped so that a later
// release can tell what wrote a file it finds.
func (c *Config) normalize() {
	c.Version = CurrentVersion

	if c.Settings.DNSServer == "" {
		c.Settings.DNSServer = DefaultDNSServer
	}
	// An empty value means the field was left out; an unrecognised one means a
	// typo. Either way the default is the only sensible reading, and writing
	// it back makes the choice visible in the file.
	if !publicip.IsKnown(c.Settings.IPProvider) {
		c.Settings.IPProvider = publicip.DefaultID
	}

	if len(c.Profiles) == 0 {
		d := Default()
		c.Profiles = d.Profiles
		c.Proxies = d.Proxies
	}
	seen := map[string]bool{}
	for i := range c.Proxies {
		p := &c.Proxies[i]
		if p.ID == "" || seen[p.ID] {
			p.ID = fmt.Sprintf("proxy-%d", i+1)
		}
		seen[p.ID] = true
		if p.Type == "" {
			p.Type = ProxySOCKS5
		}
	}
	for i := range c.Profiles {
		if pr := &c.Profiles[i]; pr.DefaultAction == "" {
			pr.DefaultAction = ActionDirect
		}
	}
	if c.FindProfile(c.ActiveProfile) == nil {
		c.ActiveProfile = c.Profiles[0].Name
	}
}

// Path is the file this config was loaded from.
func (c *Config) Path() string { return c.path }

// SetPath overrides the save location.
func (c *Config) SetPath(p string) { c.path = p }

// header is written above the document so someone opening the file knows what
// it is and that the interface owns it.
const header = `# Goxifier configuration.
#
# Rewritten whenever a setting changes in the interface, so edit it with
# Goxifier closed or the change will be overwritten.
#
# Rules are matched in order, top to bottom, and the first match wins. A
# connection matches a rule only when its application, target host and target
# port all match; an empty field matches anything.

`

// Save atomically writes the config to disk.
func (c *Config) Save() error {
	c.mu.RLock()
	var buf bytes.Buffer
	buf.WriteString(header)
	err := toml.NewEncoder(&buf).Encode(c)
	data := buf.Bytes()
	c.mu.RUnlock()
	if err != nil {
		return err
	}
	if c.path == "" {
		p, err := DefaultPath()
		if err != nil {
			return err
		}
		c.path = p
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0o755); err != nil {
		return err
	}
	tmp := c.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, c.path)
}
