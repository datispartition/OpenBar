package main

import (
	"testing"
	"time"
)

func TestRealManualTradePnL(t *testing.T) {
	long := realManualTrade{Side:"long", Amount:"2", EntryPrice:"100", ExitPrice:"110", Fee:"1"}
	if got, ok := realManualTradePnL(long); !ok || got != "19" {
		t.Fatalf("long PnL = %q, valid=%v; want 19", got, ok)
	}
	short := realManualTrade{Side:"short", Amount:"2", EntryPrice:"100", ExitPrice:"90", Fee:"1"}
	if got, ok := realManualTradePnL(short); !ok || got != "19" {
		t.Fatalf("short PnL = %q, valid=%v; want 19", got, ok)
	}
	if _, ok := realManualTradePnL(realManualTrade{Side:"long", Amount:"1", EntryPrice:"100", ExitPrice:"110", Fee:"bad"}); ok {
		t.Fatal("invalid fee unexpectedly accepted")
	}
}

func TestValidRealJournalManualTrade(t *testing.T) {
	trade := realManualTrade{
		ID:"manual-1", Profile:"profile-1", Symbol:"SOLUSDT", Side:"long",
		Amount:"2", EntryPrice:"100", ExitPrice:"110", Fee:"1", PnL:"19",
		At:time.Unix(1760000000, 0),
	}
	if !validRealJournal(realJournal{ManualTrades:[]realManualTrade{trade}}) {
		t.Fatal("valid manual trade journal rejected")
	}
	trade.Fee = "not-a-number"
	if validRealJournal(realJournal{ManualTrades:[]realManualTrade{trade}}) {
		t.Fatal("invalid manual trade fee accepted")
	}
}
