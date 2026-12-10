package core

import "testing"

func TestPoolConfigDefaults(t *testing.T) {
	cfg, err := PoolConfig("postgres://u:p@localhost/db")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxConns < 8 || cfg.MaxConns > 64 || cfg.ConnConfig.RuntimeParams["statement_timeout"] != "10s" {
		t.Fatalf("defaults not applied: %d %v", cfg.MaxConns, cfg.ConnConfig.RuntimeParams)
	}
	cfg, err = PoolConfig("postgres://u:p@localhost/db?pool_max_conns=3&statement_timeout=1s")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxConns != 3 || cfg.ConnConfig.RuntimeParams["statement_timeout"] != "1s" {
		t.Fatalf("URL settings overridden: %d %v", cfg.MaxConns, cfg.ConnConfig.RuntimeParams)
	}
}
