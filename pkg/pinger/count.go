package pinger

// StatusCounts is the number of hosts of each status.
type StatusCounts struct{ Up, Down, Pending, Excluded int }

// CountByCIDR returns the number of hosts of each status for each CIDR of the monitored
// hosts. It does not copy the hosts. Like a snapshot (see copyHosts), it releases the lock
// between batches, so that the probes do not wait for it. So the counts of two hosts can be
// from different moments.
func (e *Engine) CountByCIDR() map[string]StatusCounts {
	e.mu.RLock()
	hosts := e.hosts
	e.mu.RUnlock()

	res := make(map[string]StatusCounts)
	e.mu.RLock()
	defer e.mu.RUnlock()
	i := 0
	for _, h := range hosts {
		if i > 0 && i%snapshotBatch == 0 {
			e.mu.RUnlock()
			if e.betweenBatches != nil {
				e.betweenBatches()
			}
			e.mu.RLock()
		}
		i++
		n := res[h.CIDR]
		switch {
		case h.IsExcluded || h.Status == StatusExcluded:
			n.Excluded++
		case h.Status == StatusUp:
			n.Up++
		case h.Status == StatusDown:
			n.Down++
		case h.Status == StatusPending:
			n.Pending++
		}
		res[h.CIDR] = n
	}
	return res
}
