# Changelog

All notable changes to **Teldeck** are documented in this file.

## [2.0.0] - 2026-12-22

### Added
- **Unified Teldeck Open-Source Identity**: Renamed module (`github.com/9904099/teldeck`), binary (`teldeck`), Docker image, Web UI branding, and fnOS native package (`appname = teldeck`, `Teldeck_2.0.0_x86.fpk`), with `TELDECK_*` environment variables and seamless fallback to legacy `TMD_*` variables.
- **PC Xunlei Desktop Experience**:
  - Redesigned 3-pane workspace with direct Transmission Center navigation (`正在下载` / `已完成`).
  - Added single-file and batch **New Download Task** modal supporting custom file names, per-task target root/subdirectory override, flat directory mode, start-paused, queue prioritization, and stale cross-page selection scope switching (`仅当前页已选` / `本会话全部已选`).
  - Added desktop right-click task context menu and persistent bottom status bar with live SVG download speed sparkline, quick concurrency/speed-limit popover, and disk free-space indicator.
- **Mobile H5 & Dynamic Resolution Support**:
  - Full responsive breakpoints (`>=1440px`, `1025–1439px`, `769–1024px` icon rail, `<=768px` H5 mobile with `100dvh` and `safe-area-inset` support).
  - Mobile bottom tab bar, master-detail conversation navigation, compact media cards, collapsible download filter drawer, and touch bottom-sheet action menu.
- **High-Speed Per-DC Parallel Download Engine**:
  - Per-DC 4-connection MTProto download pool with `512 KiB` parallel chunk pipeline to eliminate cross-DC download stalls.
  - Runtime download tuning API (`GET/PUT /api/settings/download`) for live concurrency, parallel chunk count, and global speed limit adjustments.
- **Lazy Per-Level Directory Picker**:
  - Added `GET /api/download-directories/children` and `X-Directory-Mode: roots` fast path to eliminate disk-walk timeouts on large NAS volumes, complete with clickable breadcrumbs, instant filtering, read-only hints, and multi-root save-path badges.
- **Cross-Platform & Generic fnOS Support**:
  - Added Windows/macOS/Linux cross-compilation support (`linux/amd64`, `linux/arm64`, `darwin/arm64`, `windows/amd64`).
  - Generalized fnOS native installer wizard to support arbitrary HTTPS origins, custom ports (`1024–65535`), optional `frame-ancestor` embedding origin, optional unicast IPv4 mobile API binding, dynamic `index.cgi` redirect, and upgrade-time origin preservation.
  - Added GitHub Actions CI and Release workflows.

### Changed
- Merged redundant「已下载文件」management directly into the「已完成」queue with explicit record-only vs. delete-local-file confirmation.
- Replaced media pagination bottlenecks with infinite-scroll lazy loading (`30/50/100` batch size) and a 4-concurrent `IntersectionObserver` viewport thumbnail queue.

## [1.0.0] - 2026-09-04

### Added
- Initial open-source release of Teldeck with Go single-binary architecture, embedded Web UI, QR/2FA Telegram login, application-level SOCKS5/HTTP proxy management, SQLite catalog & resumable `.part` download queue, HTTP Range media preview, and fnOS packaging baseline.
