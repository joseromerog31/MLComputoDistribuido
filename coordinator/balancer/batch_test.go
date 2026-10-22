package balancer

import "testing"

func TestSplitBatch(t *testing.T) {
	records := make([]PredictionRecord, 300)
	for i := range records {
		records[i].ID = int64(i + 1)
	}
	chunks := splitBatch(records, 3)
	if len(chunks) != 3 {
		t.Fatalf("esperaba 3 chunks, recibi %d", len(chunks))
	}
	for i, c := range chunks {
		if len(c) != 100 {
			t.Errorf("chunk %d tiene %d elementos, esperaba 100", i, len(c))
		}
	}
}

func TestSplitBatchWithRemainder(t *testing.T) {
	chunks := splitBatch(make([]PredictionRecord, 7), 3)
	if len(chunks) != 3 || len(chunks[0]) != 3 || len(chunks[1]) != 2 || len(chunks[2]) != 2 {
		t.Fatalf("distribucion incorrecta: %+v", chunks)
	}
}
