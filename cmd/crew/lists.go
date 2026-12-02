package main

// Lists of values as a sentence gives them: "low, medium or high".

import "strings"

// orList lists items as a sentence does: "low, medium or high".
func orList[T ~string](items []T) string { return listJoin(items, " or ") }

// andList lists items as a sentence does: "Structure, Plan and Constraints".
func andList[T ~string](items []T) string { return listJoin(items, " and ") }

// listJoin joins items with commas, and the last two with last (" or ", say).
func listJoin[T ~string](items []T, last string) string {
	s := make([]string, len(items))
	for i, item := range items {
		s[i] = string(item)
	}
	if len(s) < 2 {
		return strings.Join(s, "")
	}
	return strings.Join(s[:len(s)-1], ", ") + last + s[len(s)-1]
}
