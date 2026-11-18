package database

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestInsertHistoryPrune(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")

	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	ctx := context.Background()
	base := time.Now().Add(-30 * time.Minute).Truncate(time.Second)

	items := make([]Measurement, 0, 60)
	for i := 0; i < 60; i++ {
		success := i%10 != 0 // 6 perdas em 60 medições
		m := Measurement{
			Target:  "Google",
			TS:      base.Add(time.Duration(i) * time.Second),
			RTT:     time.Duration(10+i%5) * time.Millisecond,
			Success: success,
		}
		if !success {
			m.RTT = 0
		}
		items = append(items, m)
	}
	if err := db.InsertBatch(ctx, items); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	buckets, err := db.HistoryBuckets(ctx, "Google", base, base.Add(60*time.Second), 6)
	if err != nil {
		t.Fatalf("HistoryBuckets: %v", err)
	}
	if len(buckets) == 0 {
		t.Fatal("nenhum bucket retornado")
	}

	var samples, received int
	for _, b := range buckets {
		samples += b.Samples
		received += b.Received
		if b.Received > 0 && (b.MinRTT < 10*time.Millisecond || b.MaxRTT > 14*time.Millisecond) {
			t.Fatalf("faixa de RTT inesperada no bucket %v: min=%v max=%v", b.TS, b.MinRTT, b.MaxRTT)
		}
	}
	if samples != 60 {
		t.Fatalf("samples = %d, esperado 60", samples)
	}
	if received != 54 {
		t.Fatalf("received = %d, esperado 54", received)
	}

	// Um destino diferente não deve aparecer na consulta.
	other, err := db.HistoryBuckets(ctx, "Outro", base, base.Add(60*time.Second), 6)
	if err != nil {
		t.Fatalf("HistoryBuckets (outro): %v", err)
	}
	if len(other) != 0 {
		t.Fatalf("esperado nenhum bucket para destino sem dados, obtido %d", len(other))
	}

	removed, err := db.Prune(ctx, base.Add(60*time.Second))
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if removed != 60 {
		t.Fatalf("removidos = %d, esperado 60", removed)
	}
}
