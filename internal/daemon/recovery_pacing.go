package daemon

import "sync"

const adoptionConcurrency = 4

func runBounded(jobs []func(), limit int) {
	if limit < 1 {
		limit = 1
	}
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	for _, job := range jobs {
		wg.Add(1)
		sem <- struct{}{}
		go func(run func()) {
			defer wg.Done()
			defer func() {
				_ = recover()
				<-sem
			}()
			run()
		}(job)
	}
	wg.Wait()
}
