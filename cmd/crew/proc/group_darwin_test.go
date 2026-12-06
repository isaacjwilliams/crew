package proc

import "testing"

// requireGroups does nothing on a Mac, whose groups need no service.
func requireGroups(*testing.T) {}
