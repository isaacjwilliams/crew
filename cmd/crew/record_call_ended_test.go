package main

import "testing"

func TestCallEndedRecordRefusals(t *testing.T) {
	const result = "a call_ended record holds a result when its call returned, and only then"
	checkPayloadRefusals(t, map[string]string{
		`"call_ended":{"call":"","outcome":"stopped","turns":3,"usage":{"models":null,"context":0}}`:                                                          "a call_ended record needs its call",
		`"call_ended":{"call":"aaaaaaaa","outcome":"crashed","turns":3,"usage":{"models":null,"context":0}}`:                                                  "'crashed' isn't how a call ends: give one of returned, refused, cut_short, usage_limited, cannot_resume, failed or stopped",
		`"call_ended":{"call":"aaaaaaaa","outcome":"refused","turns":3,"usage":{"models":null,"context":0}}`:                                                  "a call_ended record of a refused return needs why",
		`"call_ended":{"call":"aaaaaaaa","outcome":"failed","turns":3,"usage":{"models":null,"context":0}}`:                                                   "a call_ended record of a failed call needs why",
		`"call_ended":{"call":"aaaaaaaa","outcome":"returned","turns":3,"usage":{"models":null,"context":0}}`:                                                 result,
		`"call_ended":{"call":"aaaaaaaa","outcome":"stopped","turns":3,"usage":{"models":null,"context":0},"result":{}}`:                                      result,
		`"call_ended":{"call":"aaaaaaaa","outcome":"failed","why":"overloaded","died":true,"turns":3,"usage":{"models":null,"context":0}}`:                    "a call_ended record says a call died only when it was cut short",
		`"call_ended":{"call":"aaaaaaaa","outcome":"cut_short","died":true,"turns":3,"usage":{"models":null,"context":0}}`:                                    "a call_ended record of a call that died needs why",
		`"call_ended":{"call":"aaaaaaaa","outcome":"failed","why":"overloaded","until":"2026-12-16T15:00:00Z","turns":3,"usage":{"models":null,"context":0}}`: "a call_ended record says when a usage limit lifts only for a call that reached one",
		`"call_ended":{"call":"aaaaaaaa","outcome":"stopped","turns":3,"usage":{"models":null,"context":0}}`:                                                  "it ends aaaaaaaa, which no line adds as a call",
	})
}
