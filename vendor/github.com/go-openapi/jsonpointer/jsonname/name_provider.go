// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package jsonname

import (
	"reflect"
	"sync"
)

// DefaultJSONNameProvider is the default cache for types.
var DefaultJSONNameProvider = NewNameProvider() //nolint:gochecknoglobals // default settings, for backward compatible package-level settings

var _ providerIface = (*NameProvider)(nil)

// NameProvider represents an object capable of translating from go property names to json property
// names.
//
// Rules:
//
//   - only exported fields with a non-empty json tag are considered;
//   - a field with "-" as its json name is ignored, including when the tag has options, as in `json:"-,"`;
//   - a field with a tag that only has options, such as `json:",omitempty"`, keeps its Go name as json name;
//   - an exported anonymous struct field has its fields promoted into the parent, and its own json tag is ignored;
//   - conflicts are resolved like in [encoding/json]: a shallower field wins over a deeper one; at equal depth, a
//     conflict discards all conflicting fields unless exactly one has an explicit json name.
//
// This type is thread-safe.
//
// See [github.com/go-openapi/jsonpointer.Pointer] for an example.
type NameProvider struct {
	lock  *sync.Mutex
	index map[reflect.Type]nameIndex
}

// NewNameProvider creates a new name provider.
func NewNameProvider() *NameProvider {
	return &NameProvider{
		lock:  &sync.Mutex{},
		index: make(map[reflect.Type]nameIndex),
	}
}

// typeOfSubject returns the type of a document subject, dereferencing pointers.
//
// It returns nil for an untyped nil subject, which resolves to an empty name index rather than
// panicking in [reflect.Value.Type].
func typeOfSubject(subject any) reflect.Type {
	rValue := reflect.Indirect(reflect.ValueOf(subject))
	if !rValue.IsValid() {
		return nil
	}

	return rValue.Type()
}

// GetJSONNames gets all the json property names for a type.
func (n *NameProvider) GetJSONNames(subject any) []string {
	n.lock.Lock()
	defer n.lock.Unlock()
	tpe := typeOfSubject(subject)
	names, ok := n.index[tpe]
	if !ok {
		names = n.makeNameIndex(tpe)
	}

	res := make([]string, 0, len(names.jsonNames))
	for k := range names.jsonNames {
		res = append(res, k)
	}
	return res
}

// GetJSONName gets the json name for a go property name.
//
// When several fields share this go name, it returns the json name of the shallowest one, then of the first one
// declared.
func (n *NameProvider) GetJSONName(subject any, name string) (string, bool) {
	tpe := typeOfSubject(subject)
	return n.GetJSONNameForType(tpe, name)
}

// GetJSONNameForType gets the json name for a go property name on a given type.
func (n *NameProvider) GetJSONNameForType(tpe reflect.Type, name string) (string, bool) {
	n.lock.Lock()
	defer n.lock.Unlock()
	names, ok := n.index[tpe]
	if !ok {
		names = n.makeNameIndex(tpe)
	}
	nme, ok := names.goNames[name]
	return nme, ok
}

// GetGoName gets the go name for a json property name.
func (n *NameProvider) GetGoName(subject any, name string) (string, bool) {
	tpe := typeOfSubject(subject)
	return n.GetGoNameForType(tpe, name)
}

// GetGoNameForType gets the go name for a given type for a json property name.
func (n *NameProvider) GetGoNameForType(tpe reflect.Type, name string) (string, bool) {
	n.lock.Lock()
	defer n.lock.Unlock()
	names, ok := n.index[tpe]
	if !ok {
		names = n.makeNameIndex(tpe)
	}
	nme, ok := names.jsonNames[name]
	return nme, ok
}

// GetFieldIndexForType gets the index path of the field for a given type for a json property name.
//
// The path follows the conventions of [reflect.Value.FieldByIndex]. Callers must not modify it.
func (n *NameProvider) GetFieldIndexForType(tpe reflect.Type, name string) ([]int, bool) {
	n.lock.Lock()
	defer n.lock.Unlock()

	names, ok := n.index[tpe]
	if !ok {
		names = n.makeNameIndex(tpe)
	}
	index, ok := names.indexes[name]

	return index, ok
}

func (n *NameProvider) makeNameIndex(tpe reflect.Type) nameIndex {
	names := buildNameIndex(structTypeOf(tpe), taggedFieldRule)
	n.index[tpe] = names
	return names
}
