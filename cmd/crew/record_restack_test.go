package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestRestackRecordRefusals(t *testing.T) {
	fields := []string{"reason", "branch", "from", "base", "cut", "onto", "new_base"}
	cases := map[string]string{}
	for _, blank := range fields {
		var kv []string
		for _, f := range fields {
			if f != blank {
				kv = append(kv, fmt.Sprintf("%q:%q", f, f+"-value"))
			}
		}
		cases[`"restack":{`+strings.Join(kv, ",")+`}`] = "a restack record needs its reason, its branch, the bases it moves from and to, and the commits it moves from and onto"
	}
	checkPayloadRefusals(t, cases)
}

func TestRestackEndedRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"restack_ended":{"restack":""}`:                                      "a restack_ended record needs its restack",
		`"restack_ended":{"restack":"aaaaaaaa","pushed":true,"refused":"no"}`: "a restack_ended record says the push went through or was refused, not both",
		`"restack_ended":{"restack":"aaaaaaaa","pushed":true}`:                "it ends aaaaaaaa, which no line adds as a restack",
	})
}
