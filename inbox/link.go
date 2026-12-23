package inbox

import "net/url"

// LinkKind is adapter-supplied provenance, not a classification inferred from URL syntax.
type LinkKind string

const (
	LinkUnknown LinkKind = ""
	LinkParent  LinkKind = "parent"
	LinkEvent   LinkKind = "event"
)

// Enrichment may improve a confirmed parent link but cannot retarget a historical event or an unknown saved link.
func (n *Notification) enrichLink(fresh Notification) {
	if fresh.URL == "" {
		return
	}
	if n.URL == fresh.URL {
		// An identical destination can recover missing provenance without losing known event identity.
		if fresh.LinkKind == LinkEvent || n.LinkKind != LinkEvent && fresh.LinkKind == LinkParent {
			n.LinkKind, n.LinkParentURL = fresh.LinkKind, fresh.LinkParentURL
		}
		return
	}
	if n.URL != "" && (n.LinkKind != LinkParent || fresh.LinkKind != LinkEvent ||
		fresh.LinkParentURL != n.URL || !sameOrigin(n.URL, fresh.URL)) {
		return
	}
	n.URL, n.LinkKind, n.LinkParentURL = fresh.URL, fresh.LinkKind, fresh.LinkParentURL
}

func sameOrigin(a, b string) bool {
	old, err := url.Parse(a)
	if err != nil || old.Scheme == "" || old.Host == "" {
		return false
	}
	next, err := url.Parse(b)
	return err == nil && old.Scheme == next.Scheme && old.Host == next.Host
}
