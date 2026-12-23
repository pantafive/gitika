package conversation

import (
	"slices"
	"time"

	"github.com/pantafive/gitika/forge"
)

type OpenThread struct {
	Account          forge.AccountID `json:"account"`
	Repository       string          `json:"repository"`
	Number           int             `json:"number"`
	Title            string          `json:"title"`
	URL              string          `json:"url"`
	Author           forge.Actor     `json:"author"`
	Thread           Thread          `json:"thread"`
	IsOwnPullRequest bool            `json:"isOwnPullRequest"`
	HasParticipated  bool            `json:"hasParticipated"`
	HasMention       bool            `json:"hasMention"`
	IsLastByViewer   bool            `json:"isLastByViewer"`
	UpdatedAt        time.Time       `json:"updatedAt"`
}

func (c Conversation) OpenThreads(viewer string) []OpenThread {
	var threads []OpenThread
	isOwn := sameLogin(c.Author.Login, viewer)
	mentions := mentionOf(viewer)
	for _, thread := range c.Threads {
		if len(thread.Comments) == 0 {
			continue
		}
		participated := slices.ContainsFunc(thread.Comments, func(remark Remark) bool {
			return sameLogin(remark.Author.Login, viewer)
		})
		mentioned := slices.ContainsFunc(thread.Comments, func(remark Remark) bool { return mentions(remark.Body) })
		if !isOwn && !participated && !mentioned {
			continue
		}
		last := thread.Comments[len(thread.Comments)-1]
		threads = append(threads, OpenThread{
			Account: c.Account, Repository: c.Repository, Number: c.Number,
			Title: c.Title, URL: c.URL, Author: c.Author, Thread: thread,
			IsOwnPullRequest: isOwn, HasParticipated: participated, HasMention: mentioned,
			IsLastByViewer: sameLogin(last.Author.Login, viewer), UpdatedAt: last.CreatedAt,
		})
	}
	return threads
}

func (b *Board) OpenThreads() []OpenThread {
	var threads []OpenThread
	for _, conversation := range b.conversations {
		threads = append(threads, conversation.OpenThreads(b.viewer)...)
	}
	return threads
}
