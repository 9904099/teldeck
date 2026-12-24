const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const html = fs.readFileSync(path.join(__dirname, '../internal/server/web/index.html'), 'utf8');
const css = fs.readFileSync(path.join(__dirname, '../internal/server/web/conversation.css'), 'utf8');
const appJs = fs.readFileSync(path.join(__dirname, '../internal/server/web/app.js'), 'utf8');

test('v2.2.0 media search provides one-click hide-downloaded chip and multi-chat picker', () => {
  for (const id of [
    'id="media-hide-downloaded"',
    'id="media-chat-picker-wrap"',
    'id="media-chat-picker-btn"',
    'id="media-chat-picker-panel"',
    'id="media-chat-picker-search"',
    'id="media-chat-pick-all"',
    'id="media-chat-pick-current"',
    'id="media-chat-pick-clear"',
    'id="media-chat-picker-list"',
    'id="media-chat-picker-count"',
    'id="media-chat-picker-apply"',
  ]) {
    assert.ok(html.includes(id), `index.html missing ${id}`);
  }
  for (const cls of ['.media-done-pill', '.media-chat-tag', '.chat-multi-panel', '.conv-filter-bar']) {
    assert.ok(css.includes(cls), `conversation.css missing ${cls}`);
  }
});

test('v2.2.0 conversation view provides media-only, hide-downloaded, search, and select-undownloaded controls', () => {
  for (const id of [
    'id="conv-filter-bar"',
    'id="conv-media-only"',
    'id="conv-hide-downloaded"',
    'id="conv-search"',
    'id="conv-select-page"',
  ]) {
    assert.ok(html.includes(id), `index.html missing ${id}`);
  }
});

test('v2.2.0 app.js wires cross-chat media endpoints, bidirectional hide-downloaded sync, and conversation filters', () => {
  assert.match(appJs, /\/api\/accounts\/\$\{enc\(account\)\}\/media\?/);
  assert.match(appJs, /\/api\/accounts\/\$\{enc\(state\.account\)\}\/media\/selection/);
  assert.match(appJs, /\/api\/accounts\/\$\{enc\(nd\.account\)\}\/downloads/);
  assert.match(appJs, /media_only/);
  assert.match(appJs, /media-done-pill/);
  assert.match(appJs, /media-chat-tag/);
});
