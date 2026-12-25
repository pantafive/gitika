package gitlab

import (
	"net/http"
	"strconv"
	"sync"
	"time"
)

// refusalPause is how long to wait after a refusal that names no time.
const refusalPause = time.Minute

// pace follows what the server says of its rate limit. gitlab.com counts the requests of a user by the minute, those of
// the browser and git too, so the work for agents rests once half of them are spent. A server without a limit says
// nothing, and nothing waits.
type pace struct {
	mu           sync.Mutex
	refusedUntil time.Time
	restUntil    time.Time
}

// observe takes the server's clock, clockLead ahead of this computer's, since a limit is reset by it.
func (p *pace) observe(resp *http.Response, clockLead time.Duration) {
	number := func(name string) int64 {
		value, err := strconv.ParseInt(resp.Header.Get(name), 10, 64)
		if err != nil {
			return 0
		}
		return value
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if resp.StatusCode == http.StatusTooManyRequests {
		pause := refusalPause
		if seconds := number("Retry-After"); seconds > 0 {
			pause = time.Duration(seconds) * time.Second
		}
		p.refusedUntil = time.Now().Add(pause)
		p.restUntil = p.refusedUntil
		return
	}
	if number("RateLimit-Remaining")*2 < number("RateLimit-Limit") {
		p.restUntil = time.Unix(number("RateLimit-Reset"), 0).Add(-clockLead)
	}
}

func (p *pace) isRefused() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return time.Now().Before(p.refusedUntil)
}

// rest is when the work for agents may go on, zero for at once.
func (p *pace) rest() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !time.Now().Before(p.restUntil) {
		return time.Time{}
	}
	return p.restUntil
}
