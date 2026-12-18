package core

import "slices"

// Renamed is items with each one from a machine known by id renamed, by
// rename, to the name names gives for that id. names is asked once, with
// each id once, and not at all when no item has one. id is an item's host
// id, "" for an item from a machine known by name alone; such an item, and
// one whose id names gives no name for, is kept as it is.
func Renamed[T any](items []T, id func(T) string, rename func(T, string) T, names func(ids []string) map[string]string) []T {
	var ids []string
	for _, it := range items {
		if x := id(it); x != "" && !slices.Contains(ids, x) {
			ids = append(ids, x)
		}
	}
	if len(ids) == 0 {
		return items
	}
	shown := names(ids)
	out := make([]T, len(items))
	for i, it := range items {
		if n, ok := shown[id(it)]; ok && id(it) != "" {
			it = rename(it, n)
		}
		out[i] = it
	}
	return out
}
