package main

import "testing"

func TestSpikeOpenedRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"spike_opened":{"item":"","spike":"002-s"}`:         "a spike_opened record needs its item and its spike",
		`"spike_opened":{"item":"aaaaaaaa","spike":""}`:      "a spike_opened record needs its item and its spike",
		`"spike_opened":{"item":"cccccccc","spike":"002-s"}`: "it opens a spike for cccccccc, which no line adds as an item to learn",
	})
}
