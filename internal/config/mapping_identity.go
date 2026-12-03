package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
)

var mappingIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$`)

// reconcileMappingIDs keeps old clients that omit IDs compatible. Exact aliases
// match first, then an unambiguous provider/source pair allows alias renaming.
// Explicit IDs can only refer to mappings in the current Store snapshot.
func reconcileMappingIDs(previous, next []ModelMapping) error {
	byID := make(map[string]ModelMapping, len(previous))
	byAlias := make(map[string][]ModelMapping, len(previous))
	for _, m := range previous {
		byID[m.ID] = m
		byAlias[m.DownstreamModel] = append(byAlias[m.DownstreamModel], m)
	}
	claimed := make(map[string]bool, len(next))
	for _, m := range next {
		if m.ID == "" {
			continue
		}
		old, ok := byID[m.ID]
		if !ok {
			return errors.New("new mapping id must be omitted; IDs are assigned by the configuration store")
		}
		if old.SourceProvider != m.SourceProvider || old.SourceModel != m.SourceModel {
			return fmt.Errorf("mapping %q cannot change provider or source; delete the mapping before creating a new one", m.ID)
		}
		if claimed[m.ID] {
			return fmt.Errorf("duplicate mapping id %q", m.ID)
		}
		claimed[m.ID] = true
	}
	// Preserve exact aliases before considering renames so reordering aliases of
	// the same source cannot consume another row's identity.
	for i := range next {
		m := &next[i]
		if m.ID != "" {
			continue
		}
		for _, old := range byAlias[m.DownstreamModel] {
			if old.SourceProvider == m.SourceProvider && old.SourceModel == m.SourceModel && !claimed[old.ID] {
				m.ID = old.ID
				claimed[old.ID] = true
				break
			}
		}
	}
	for i := range next {
		m := &next[i]
		if m.ID != "" {
			continue
		}
		candidate := ""
		matches := 0
		for _, old := range previous {
			if !claimed[old.ID] && old.SourceProvider == m.SourceProvider && old.SourceModel == m.SourceModel {
				candidate = old.ID
				matches++
			}
		}
		if matches == 1 {
			m.ID = candidate
			claimed[candidate] = true
		} else if matches > 1 {
			return errors.New("ambiguous model alias rename requires the existing mapping id")
		}
	}
	return nil
}

// assignMissingMappingIDs is only invoked by Store load/write transactions.
// Random identities distinguish a deleted-and-recreated route from its history.
func assignMissingMappingIDs(mappings []ModelMapping) (bool, error) {
	used := make(map[string]bool, len(mappings))
	for _, m := range mappings {
		if m.ID != "" {
			if used[m.ID] {
				return false, fmt.Errorf("duplicate mapping id %q", m.ID)
			}
			used[m.ID] = true
		}
	}
	changed := false
	for i := range mappings {
		if mappings[i].ID != "" {
			continue
		}
		for {
			var bytes [16]byte
			if _, err := rand.Read(bytes[:]); err != nil {
				return false, err
			}
			id := "mapping-" + hex.EncodeToString(bytes[:])
			if used[id] {
				continue
			}
			mappings[i].ID = id
			used[id] = true
			changed = true
			break
		}
	}
	return changed, nil
}
