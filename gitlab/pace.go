package gitlab

import (
	"net/http"
	"strconv"
	"sync"
	"time"
)

// refusalPause is how long to wait after a refusal that names no time.
const refusalPause = time.Minute

// scanPause has the scans of repositories and authors, due every half a minute, come once a minute.
const scanPause = 50 * time.Second

// pace follows what the server says of its rate limit. gitlab.com counts the requests of a user by the minute, those of
// the browser and git too, so the work for agents rests once half of them are spent. A server without a limit says
// nothing, and nothing waits.
type pace struct {
	mu           sync.Mutex
	isLimited    bool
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
	p.isLimited = number("RateLimit-Limit") > 0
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

// nextScan is when a repository or an author may be read again, zero for at once. Each subscription costs requests of
// its own, so on a server with a rate limit it is read less often.
func (p *pace) nextScan() time.Time {
	next := p.rest()
	p.mu.Lock()
	defer p.mu.Unlock()
	if soonest := time.Now().Add(scanPause); p.isLimited && next.Before(soonest) {
		return soonest
	}
	return next
}
