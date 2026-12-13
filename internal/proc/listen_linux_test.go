package proc

import "testing"

func TestParseListen(t *testing.T) {
	table := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:0BB8 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 4242 1 0000000000000000 100 0 0 10 0
   1: 0100007F:A1B2 0100007F:0BB8 01 00000000:00000000 00:00000000 00000000  1000        0 4343 1 0000000000000000 20 4 30 10 -1
`
	ports := map[uint64]int{}
	parseListen(table, ports)
	if len(ports) != 1 || ports[4242] != 3000 {
		t.Fatalf("got %v", ports)
	}
}
