// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package jsonname

import (
	"cmp"
	"reflect"
	"slices"
	"strings"
)

// nameIndex holds the names resolved for a struct type.
type nameIndex struct {
	jsonNames map[string]string // json name to go name
	goNames   map[string]string // go name to json name
	indexes   map[string][]int  // json name to field index path
}

// fieldAction tells [collectFields] how to handle a struct field.
type fieldAction uint8

const (
	skipField    fieldAction = iota // ignore the field
	keepField                       // add the field as a candidate for its json name
	promoteField                    // add the fields of this embedded struct to the parent
)

// fieldRule returns the action to take for a struct field.
//
// With keepField, it also returns the json name of the field, and true if this name comes from the json tag.
type fieldRule func(sf reflect.StructField) (action fieldAction, name string, tagged bool)

// goFieldRule is the [fieldRule] for [GoNameProvider]. It follows [encoding/json].
func goFieldRule(sf reflect.StructField) (fieldAction, string, bool) {
	embedsStruct := sf.Anonymous && structTypeOf(sf.Type) != nil
	if !sf.IsExported() && !embedsStruct {
		return skipField, "", false
	}

	tag := sf.Tag.Get("json")
	if tag == "-" {
		return skipField, "", false
	}

	name, _, _ := strings.Cut(tag, ",")
	if name == "" && embedsStruct {
		return promoteField, "", false
	}

	return keepField, cmp.Or(name, sf.Name), name != ""
}

// taggedFieldRule is the [fieldRule] for [NameProvider]. It only keeps fields with a json tag.
func taggedFieldRule(sf reflect.StructField) (fieldAction, string, bool) {
	if !sf.IsExported() {
		return skipField, "", false
	}

	if sf.Anonymous {
		// An embedded field may be a named type other than a struct, such as a slice, with no field to promote.
		if structTypeOf(sf.Type) == nil {
			return skipField, "", false
		}

		return promoteField, "", false
	}

	tag := sf.Tag.Get("json")
	name, _, _ := strings.Cut(tag, ",")
	if tag == "" || name == "-" {
		return skipField, "", false
	}

	return keepField, cmp.Or(name, sf.Name), name != ""
}

// fieldEntry is a candidate field for a json name.
type fieldEntry struct {
	goName   string
	jsonName string
	index    []int // index path from the root type: its length is the depth used to resolve conflicts
	tagged   bool
}

// buildNameIndex resolves the names of the fields of tpe selected by rule.
//
// The index is empty if tpe is nil or is not a struct.
func buildNameIndex(tpe reflect.Type, rule fieldRule) nameIndex {
	fields := dominantFields(collectFields(tpe, rule))

	// Several fields may share a go name, under different json names.
	// The go name maps to the shallowest one, then to the first one declared.
	slices.SortFunc(fields, func(a, b fieldEntry) int {
		return cmp.Or(
			cmp.Compare(len(a.index), len(b.index)),
			slices.Compare(a.index, b.index),
		)
	})

	names := nameIndex{
		jsonNames: make(map[string]string, len(fields)),
		goNames:   make(map[string]string, len(fields)),
		indexes:   make(map[string][]int, len(fields)),
	}
	for _, f := range fields {
		names.jsonNames[f.jsonName] = f.goName
		names.indexes[f.jsonName] = f.index
		if _, exists := names.goNames[f.goName]; !exists {
			names.goNames[f.goName] = f.jsonName
		}
	}

	return names
}

// collectFields walks tpe breadth-first along embedded structs, and returns all the candidate fields.
//
// Like typeFields in [encoding/json], it walks every type once, at the shallowest level it appears.
// Structs that embed each other through pointers do not recurse forever.
//
// # Performance
//
// Each declared field is visited at most once, however many paths lead to its type.
//
// Copying the index paths is quadratic in the embedding depth, because a path is as long as its field is deep.
// This is deliberate: [reflect.Value.FieldByIndex] needs the full path, and [encoding/json] stores the same ones.
// A chain of 200 embedded structs with one field each takes about 0.5 ms.
//
// The cost depends only on the go types declared by the program, and each provider caches the result per type.
// A JSON document or a JSON pointer cannot increase it.
func collectFields(tpe reflect.Type, rule fieldRule) []fieldEntry {
	if tpe == nil || tpe.Kind() != reflect.Struct {
		return nil
	}

	type queued struct {
		typ   reflect.Type
		index []int // full path from the root type, copied at every level: see Performance above
	}

	var (
		candidates []fieldEntry
		current    []queued
		next       = []queued{{typ: tpe}}
		visited    = map[reflect.Type]bool{} // types walked at an earlier level

		// how many times each type is embedded at the current level and at the next one
		count     = map[reflect.Type]int{}
		nextCount = map[reflect.Type]int{}
	)

	for len(next) > 0 {
		current, next = next, current[:0]
		count, nextCount = nextCount, count
		clear(nextCount)

		for _, q := range current {
			if visited[q.typ] {
				continue
			}
			visited[q.typ] = true

			for sf := range q.typ.Fields() {
				action, name, tagged := rule(sf)

				switch action {
				case promoteField:
					embedded := structTypeOf(sf.Type)
					nextCount[embedded]++
					if nextCount[embedded] == 1 { // queue it once: count records the duplicates
						next = append(next, queued{typ: embedded, index: slices.Concat(q.index, sf.Index)})
					}

				case keepField:
					candidate := fieldEntry{
						goName:   sf.Name,
						jsonName: name,
						index:    slices.Concat(q.index, sf.Index),
						tagged:   tagged,
					}
					candidates = append(candidates, candidate)
					if count[q.typ] > 1 {
						// q.typ is embedded several times at this level: add a second candidate, so that
						// dominantFields drops the field as ambiguous.
						candidates = append(candidates, candidate)
					}

				case skipField:
				default:
				}
			}
		}
	}

	return candidates
}

// dominantFields applies the Go encoding/json conflict resolution rules: at each JSON name, the
// shallowest field wins; at equal depth, a uniquely tagged candidate wins; otherwise all candidates
// for that name are dropped.
func dominantFields(candidates []fieldEntry) []fieldEntry {
	byName := make(map[string][]fieldEntry, len(candidates))
	for _, c := range candidates {
		byName[c.jsonName] = append(byName[c.jsonName], c)
	}

	out := make([]fieldEntry, 0, len(byName))
	for _, group := range byName {
		if len(group) == 1 {
			out = append(out, group[0])

			continue
		}

		minDepth := len(group[0].index)
		for _, c := range group[1:] {
			if len(c.index) < minDepth {
				minDepth = len(c.index)
			}
		}

		var shallow []fieldEntry
		for _, c := range group {
			if len(c.index) == minDepth {
				shallow = append(shallow, c)
			}
		}

		if len(shallow) == 1 {
			out = append(out, shallow[0])

			continue
		}

		var tagged []fieldEntry
		for _, c := range shallow {
			if c.tagged {
				tagged = append(tagged, c)
			}
		}
		if len(tagged) == 1 {
			out = append(out, tagged[0])
		}
	}

	return out
}

// structTypeOf reduces tpe to the struct type it designates, dereferencing a pointer type.
//
// It returns nil when tpe is nil or does not designate a struct, so that callers may treat
// "nothing to index here" uniformly instead of panicking in [reflect.Type.NumField].
func structTypeOf(tpe reflect.Type) reflect.Type {
	if tpe == nil {
		return nil
	}

	if tpe.Kind() == reflect.Pointer {
		tpe = tpe.Elem()
	}

	if tpe.Kind() != reflect.Struct {
		return nil
	}

	return tpe
}
