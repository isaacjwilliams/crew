package main

import "testing"

// groupTools are the commands on PATH crew runs a group with: none, since it
// runs ps and lsof by their full paths.
var groupTools []string

// requireGroups lets every test on real groups run: on a Mac a group needs
// nothing but ps and lsof.
func requireGroups(t *testing.T) {}
