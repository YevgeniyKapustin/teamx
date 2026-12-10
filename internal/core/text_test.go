package core

import (
	"reflect"
	"testing"
	"time"
)

func TestExtractDecisions(t *testing.T) {
	msg := "Intro line.\n" +
		"Decision: store sessions in Postgres with tsvector search\n" +
		"**Решение:** использовать pgx вместо database/sql\n" +
		"- We decided to keep the API without a web UI for now\n" +
		"Мы решили не делать авторизацию в первой версии\n" +
		"Decision: short\n" +
		"Recorded with team_remember: Decision: something long enough here\n" +
		"undecided to go further with something\n"
	got := extractDecisions(msg)
	want := []string{
		"Decision: store sessions in Postgres with tsvector search",
		"Решение:** использовать pgx вместо database/sql",
		"We decided to keep the API without a web UI for now",
		"Мы решили не делать авторизацию в первой версии",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
}

func TestExtractPlanAndText(t *testing.T) {
	if p := extractPlan("Goal.\nPlan:\n1. a\n2. b\n\nrest"); p != "1. a\n2. b" {
		t.Fatalf("plan %q", p)
	}
	if p := extractPlan("Plan: 1) schema 2) queries.\nDecision: use pgx v5 for the store layer"); p != "1) schema 2) queries." {
		t.Fatalf("plan swallowed the decision: %q", p)
	}
	if p := extractPlan("explanation: nothing"); p != "" {
		t.Fatalf("plan %q", p)
	}
	if p := extractPlan("План: сначала схема"); p != "сначала схема" {
		t.Fatalf("plan %q", p)
	}
	if c := clip("абвгд", 3); c != "аб…" {
		t.Fatal(c)
	}
	if c := clipBytes("абв", 3); c != "а" {
		t.Fatal(c)
	}
	now := time.Now()
	if a := ago(now, now.Add(-90*time.Minute)); a != "1 h ago" {
		t.Fatal(a)
	}
	if ch := turnSplit("USER: a\nmore\nASSISTANT: b\nUSER: c"); len(ch) != 3 {
		t.Fatalf("%q", ch)
	}
}
