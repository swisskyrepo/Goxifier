package config

import (
	"errors"
	"fmt"
	"strings"
)

// Lookups and edits of the two named lists a document holds. Profiles are
// matched case insensitively throughout: they are typed by hand, and two
// differing only in capitalisation would be indistinguishable in the picker.

// FindProxy returns the proxy with the given id, or nil.
func (c *Config) FindProxy(id string) *Proxy {
	for i := range c.Proxies {
		if c.Proxies[i].ID == id {
			return &c.Proxies[i]
		}
	}
	return nil
}

// NextProxyID is the lowest unused identifier, so that removing a server and
// adding another does not leave a gap that a stale rule could point into.
func (c *Config) NextProxyID() string {
	for i := 1; ; i++ {
		id := fmt.Sprintf("proxy-%d", i)
		if c.FindProxy(id) == nil {
			return id
		}
	}
}

// FindProfile returns the profile with the given name, or nil.
func (c *Config) FindProfile(name string) *Profile {
	for i := range c.Profiles {
		if strings.EqualFold(c.Profiles[i].Name, name) {
			return &c.Profiles[i]
		}
	}
	return nil
}

// Active is the profile the engine enforces, falling back to the first one so
// that a document naming a profile that is gone still works.
func (c *Config) Active() *Profile {
	if p := c.FindProfile(c.ActiveProfile); p != nil {
		return p
	}
	if len(c.Profiles) > 0 {
		return &c.Profiles[0]
	}
	return nil
}

// profileProxyID is the server a new rule in a profile should point at: the
// one the profile already sends traffic to, so that switching the rule on does
// what the rest of the profile does.
func (c *Config) profileProxyID(p *Profile) string {
	if p.DefaultAction == ActionProxy && c.FindProxy(p.DefaultProxyID) != nil {
		return p.DefaultProxyID
	}
	for _, r := range p.Rules {
		if r.Action == ActionProxy && c.FindProxy(r.ProxyID) != nil {
			return r.ProxyID
		}
	}
	if len(c.Proxies) > 0 {
		return c.Proxies[0].ID
	}
	return ""
}

// profileName trims a name and rejects an empty one.
func profileName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("the profile needs a name")
	}
	return name, nil
}

// AddProfile appends a profile and returns it.
func (c *Config) AddProfile(name string) (*Profile, error) {
	name, err := profileName(name)
	if err != nil {
		return nil, err
	}
	if c.FindProfile(name) != nil {
		return nil, fmt.Errorf("a profile called %q already exists", name)
	}
	// The same scaffolding the stock profiles open with: the resolver rule
	// ready to switch on, and the local network kept off the proxy.
	p := Profile{
		Name:          name,
		DefaultAction: ActionDirect,
		Rules:         []Rule{{}, localNetworkRule()},
	}
	p.Rules[0] = systemDNSRule(c.profileProxyID(&p))
	c.Profiles = append(c.Profiles, p)
	return &c.Profiles[len(c.Profiles)-1], nil
}

// RenameProfile renames a profile, following the active selection.
func (c *Config) RenameProfile(oldName, newName string) error {
	newName, err := profileName(newName)
	if err != nil {
		return err
	}
	p := c.FindProfile(oldName)
	if p == nil {
		return fmt.Errorf("no profile called %q", oldName)
	}
	// A change of capitalisation is a rename of the same profile, not a clash.
	if !strings.EqualFold(p.Name, newName) && c.FindProfile(newName) != nil {
		return fmt.Errorf("a profile called %q already exists", newName)
	}
	if strings.EqualFold(c.ActiveProfile, p.Name) {
		c.ActiveProfile = newName
	}
	p.Name = newName
	return nil
}

// RemoveProfile deletes a profile, keeping at least one.
func (c *Config) RemoveProfile(name string) error {
	if len(c.Profiles) <= 1 {
		return errors.New("at least one profile must remain")
	}
	for i := range c.Profiles {
		if !strings.EqualFold(c.Profiles[i].Name, name) {
			continue
		}
		wasActive := strings.EqualFold(c.ActiveProfile, c.Profiles[i].Name)
		c.Profiles = append(c.Profiles[:i], c.Profiles[i+1:]...)
		if wasActive {
			c.ActiveProfile = c.Profiles[0].Name
		}
		return nil
	}
	return fmt.Errorf("no profile called %q", name)
}

// ProfileNames lists the profiles in order.
func (c *Config) ProfileNames() []string {
	names := make([]string, len(c.Profiles))
	for i, p := range c.Profiles {
		names[i] = p.Name
	}
	return names
}
