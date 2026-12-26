package acd

import "testing"

func TestInsertOrderedPutsPriorityCallersFirst(t *testing.T) {
	s := newActorState(&manager{})
	qs := &queueState{}
	normal1 := &waiter{id: 1, seq: 1}
	priority1 := &waiter{id: 2, seq: 2, priority: true}
	normal2 := &waiter{id: 3, seq: 3}
	priority2 := &waiter{id: 4, seq: 4, priority: true}
	for _, w := range []*waiter{normal1, priority1, normal2, priority2} {
		s.insertOrdered(w, qs)
	}
	var got []uint64
	for e := qs.waiters.Front(); e != nil; e = e.Next() {
		got = append(got, e.Value.(*waiter).id)
	}
	want := []uint64{2, 4, 1, 3}
	if len(got) != len(want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
}
