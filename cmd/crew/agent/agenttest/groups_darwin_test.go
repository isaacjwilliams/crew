package agenttest_test

import "testing"

// requireGroups lets every test on real groups run: on a Mac a group needs
// nothing but ps and lsof.
func requireGroups(t *testing.T) {}
