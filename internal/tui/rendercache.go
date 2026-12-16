package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
)

// renderedBlock is one message's cached render. ChatMessage is comparable, so
// struct equality is the change signal: a settled message compares equal on
// every later pass and its render (the expensive part) is reused verbatim,
// while the live assistant tail or a mutating tool card fails the comparison
// and is the only block re-rendered. This uses reference-equality
// change signal without giving up Go value semantics.
type renderedBlock struct {
	msg      ChatMessage
	width    int
	focused  bool
	expanded bool
	hOffset  int
	height   int
	rendered string
	groupKey string
}

// renderCache holds rendered transcript blocks in message order. It is a value
// field on Model so it travels with the Bubble Tea model copy; the backing
// array is shared through the slice header.
type renderCache struct {
	blocks []renderedBlock
	// groups caches the compact header independently from child message renders,
	// so collapsing a group never discards its expanded children from cache.
	groups map[int]renderedBlock
	// width is the epoch the cached renders belong to. A resize invalidates
	// every block, because wrapping depends on the width.
	width int
	// renders counts real block renders. It is the seam the cache tests assert
	// against; production never reads it.
	renders int
}

// reset drops every block, e.g. when the width epoch changes.
func (c *renderCache) reset(width int) {
	c.blocks = c.blocks[:0]
	c.groups = make(map[int]renderedBlock)
	c.width = width
}

// invalidate drops every cached render without adopting a new width. A theme
// switch recolours text at the same width, so the width epoch must not be
// mistaken for a resize — but the cached strings hold the old colours and are
// unusable.
func (c *renderCache) invalidate() {
	c.blocks = c.blocks[:0]
	c.groups = make(map[int]renderedBlock)
	c.width = -1
}

// lookup returns the cached render for index i when neither the message nor the
// width changed since it was stored.
func (c *renderCache) lookup(i int, msg ChatMessage, width int, focused, expanded bool, hOffset int) (string, bool) {
	if i >= len(c.blocks) {
		return "", false
	}
	b := c.blocks[i]
	if b.msg == msg && b.width == width && b.focused == focused && b.expanded == expanded && b.hOffset == hOffset && b.groupKey == "" {
		return b.rendered, true
	}
	return "", false
}

func (c *renderCache) lookupGroup(i int, msg ChatMessage, width int, focused, expanded bool, key string) (string, bool) {
	b, ok := c.groups[i]
	if ok && b.msg == msg && b.width == width && b.focused == focused && b.expanded == expanded && b.groupKey == key {
		return b.rendered, true
	}
	return "", false
}

// store records a fresh render for index i, growing the cache in message order.
func (c *renderCache) store(i int, msg ChatMessage, width int, focused, expanded bool, hOffset int, rendered string) {
	b := renderedBlock{msg: msg, width: width, focused: focused, expanded: expanded, hOffset: hOffset, height: renderedHeight(rendered), rendered: rendered}
	c.renders++
	if i < len(c.blocks) {
		c.blocks[i] = b
		return
	}
	c.blocks = append(c.blocks, b)
}

func (c *renderCache) storeGroup(i int, msg ChatMessage, width int, focused, expanded bool, key, rendered string) {
	if c.groups == nil {
		c.groups = make(map[int]renderedBlock)
	}
	c.groups[i] = renderedBlock{
		msg: msg, width: width, focused: focused, expanded: expanded,
		height: renderedHeight(rendered), rendered: rendered, groupKey: key,
	}
	c.renders++
}

// ensureSlot keeps message-indexed geometry aligned even when a collapsed
// group renders only its independent header block.
func (c *renderCache) ensureSlot(i int, msg ChatMessage, width int) {
	for len(c.blocks) <= i {
		c.blocks = append(c.blocks, renderedBlock{})
	}
	if c.blocks[i].msg != msg {
		c.blocks[i] = renderedBlock{msg: msg, width: width, groupKey: "collapsed-group-child"}
	}
}

// trim drops blocks for messages that no longer exist.
func (c *renderCache) trim(n int) {
	if n < len(c.blocks) {
		c.blocks = c.blocks[:n]
	}
	for i := range c.groups {
		if i >= n {
			delete(c.groups, i)
		}
	}
}

// renderMessages joins cached transcript blocks. Adjacent settled exploration
// results share one compact group block until the user expands that group.
func (m *Model) renderMessages() string {
	if len(m.messages) == 0 {
		m.cache.trim(0)
		m.spans = nil
		chatW := m.chatContentWidth()
		if chatW <= 0 {
			chatW = m.width
		}
		banner := m.renderWelcome(chatW, m.viewport.Height())
		if m.viewport.Height() > lipgloss.Height(banner) && chatW > 0 {
			return lipgloss.Place(chatW, m.viewport.Height(), lipgloss.Center, lipgloss.Center, banner)
		}
		return banner
	}
	// Width is the cache epoch: a resize invalidates every block at once.
	if m.cache.width != m.width {
		m.cache.reset(m.width)
	}
	focus := m.focusedItem
	if focus >= len(m.messages) {
		focus = len(m.messages) - 1
	}
	// focus < 0 means no highlight (esc cleared the selection).
	parts := make([]string, 0, len(m.messages))
	spans := make([]itemSpan, len(m.messages))
	start := 0
	for i := 0; i < len(m.messages); {
		msg := m.messages[i]
		if group, ok := explorationGroupStarting(m.messages, i); ok {
			expanded := m.explorationGroupExpanded(group.start)
			groupFocused := focus >= group.start && focus <= group.end
			if !expanded && groupFocused {
				focus = group.start
				m.focusedItem = group.start
			}
			headerFocused := groupFocused && !expanded
			header, cached := m.cache.lookupGroup(group.start, msg, m.width, headerFocused, expanded, group.summary)
			if !cached {
				header = m.renderExplorationGroupHeader(group, expanded, headerFocused)
				m.cache.storeGroup(group.start, msg, m.width, headerFocused, expanded, group.summary, header)
			}
			parts = append(parts, header)
			headerHeight := m.cache.groups[group.start].height
			groupStart := start
			start += headerHeight
			if !expanded {
				for child := group.start; child <= group.end; child++ {
					m.cache.ensureSlot(child, m.messages[child], m.width)
				}
				spans[group.start] = itemSpan{start: groupStart, lines: headerHeight}
				for child := group.start + 1; child <= group.end; child++ {
					spans[child] = itemSpan{start: groupStart}
				}
				i = group.end + 1
				continue
			}
			for child := group.start; child <= group.end; child++ {
				childMsg := m.messages[child]
				focused := child == focus
				off := m.hOffset[child]
				var rendered string
				if r, ok := m.cache.lookup(child, childMsg, m.width, focused, true, off); ok {
					rendered = r
				} else {
					rendered = m.renderExplorationChild(child, childMsg, focused)
					m.cache.store(child, childMsg, m.width, focused, true, off, rendered)
				}
				parts = append(parts, rendered)
				h := m.cache.blocks[child].height
				spans[child] = itemSpan{start: start, lines: h}
				start += h
			}
			i = group.end + 1
			continue
		}

		focused := i == focus
		expanded := m.expanded[i] || m.liveTail(i, msg)
		off := m.hOffset[i]
		var rendered string
		if r, ok := m.cache.lookup(i, msg, m.width, focused, expanded, off); ok {
			rendered = r
		} else {
			rendered = m.renderChatItemView(i, msg, focused)
			m.cache.store(i, msg, m.width, focused, expanded, off, rendered)
		}
		parts = append(parts, rendered)
		// Height is cached with the block, so a settled item costs no re-scan.
		h := m.cache.blocks[i].height
		spans[i] = itemSpan{start: start, lines: h}
		start += h
		i++
	}
	m.spans = spans
	m.cache.trim(len(m.messages))
	return strings.Join(parts, "\n")
}

// markDirty records that the rendered transcript changed but the viewport has
// not seen it yet. Streamed chunks use this instead of SetContent so N tokens
// between frames cost N appends and one viewport update, applied by the shared
// clock tick (animclock.go).
func (m *Model) markDirty() {
	m.dirty = true
}

// flushTranscript applies the cached transcript to the viewport. It preserves
// the original autoscroll contract: only a viewport already at the bottom
// moves, so a user who scrolled up stays where they are.
func (m *Model) flushTranscript() {
	atBottom := m.viewport.AtBottom()
	// The companion moves from the welcome to the composer on the first item.
	if m.ready && (len(m.messages) == 0 || len(m.spans) == 0) {
		m.viewport.SetHeight(m.viewportHeight())
	}
	m.viewport.SetContent(m.renderMessages())
	m.dirty = false
	m.viewportFlushes++
	if atBottom {
		m.viewport.GotoBottom()
	}
}

// flushNow applies the transcript immediately for discrete events (tool start,
// tool result, notices, turn end): they belong to the next frame, not the one
// after that. A pending coalescing tick still fires and finds nothing to do.
func (m *Model) flushNow() {
	m.flushTranscript()
}
