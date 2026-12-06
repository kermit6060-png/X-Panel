[[ 简体中文 ]](https://github.com/kermit6060-png/xqu-panel/blob/main/README.md) |
[[ English ]](https://github.com/kermit6060-png/xqu-panel/blob/main/README_EN.md)

<div align="center">


# X-Panel

[![GitHub Release](https://img.shields.io/github/v/release/kermit6060-png/xqu-panel?color=0F766E&label=Release)](https://github.com/kermit6060-png/xqu-panel/releases)
[![GitHub](https://img.shields.io/badge/GitHub-X--Panel-242424?logo=github)](https://github.com/kermit6060-png/xqu-panel)
[![Docker](https://img.shields.io/badge/GHCR-Docker-1c7aed?logo=docker&logoColor=fff)](https://github.com/kermit6060-png/xqu-panel/pkgs/container/xqu-panel)

**A modern, lightweight, self-hosted website navigation & webpage bookmarks panel.**

<p align="center">
</p>

</div>

---

## ✨ Visual Tour & Key Features

### 1) Cohesive Minimalist Design & Adaptive Light / Dark Themes

<table>
  <tr>
    <td width="50%" align="center">
      <sub>Light Mode (Mint-Blue Wallpaper + Unified Frosted Topbar)</sub>
    </td>
    <td width="50%" align="center">
      <sub>Dark Mode (Independent Dark Overlay + Low-Glare Frosted Controls)</sub>
    </td>
  </tr>
</table>

- **Visually Cohesive Everywhere**: From the topbar, search box, and segmented tabs to the settings center and edit modals, every surface shares consistent corner geometry, refined spacing, monoline icons, and a restrained deep-teal palette.
- **Adaptive Themes & Dynamic Wallpapers**: Supports `Auto / Light / Dark` modes with independent light and dark wallpaper overlays, automatic visible-area luminance sensing for text contrast, soft glare-free dark hover accents, plus a crisp **Clean Canvas** mode when no wallpaper is used.
- **Unified Single-Row Topbar**: Brings together the brand title (supporting both native text selection/copy and double-click inline rename), live clock & date, mode switch, multi-engine search (`/` shortcut & IME-safe Enter), plus theme, network switch, settings, and collapse-all controls.
- **Ready Out of the Box**: First launch initializes curated sample groups, links, and offline HD icons and wallpapers for an immediately polished dashboard.

---

### 2) Dual Modes: Website Navigation + Webpage Bookmarks & Fluid Interactions

<table>
  <tr>
    <td width="50%" align="center">
      <sub>Webpage Bookmarks (Pin Badges + Minimal Hover Actions + Inline Group Tools)</sub>
    </td>
    <td width="50%" align="center">
      <sub>Left Group Catalog Track (Hover labels & one-click smooth jump)</sub>
    </td>
  </tr>
</table>

- **Dual Purpose Modes**: Website mode offers Compact Icon Grid and Detail Card layouts with native `<a>` links (`Ctrl / Cmd / Shift` click support); Webpage mode is tailored for articles, guides, and news links with one-click pin badges and clean quick actions.
- **Intuitive Everyday Interactions**: Long-press to drag-and-drop items across groups, drag groups directly by their handle to reorder, double-click titles or group names to rename in place, and double-click any item to edit. Collapse/expand individual groups with remembered state, or toggle all groups from the topbar.
- **Left Catalog Track & Live Cross-Field Search**: Hover catalog dots to preview group labels and jump smoothly; live search persists across mode switches and matches titles, URLs, descriptions, and multi-line notes.

---

### 3) Global Network Switch & Multi-Link Context Menu

<table>
  <tr>
    <td width="50%" align="center">
      <sub>Global Network Switch (One-Click Switching Across Default / 2nd / 3rd Links)</sub>
    </td>
    <td width="50%" align="center">
      <sub>Enhanced Context Menu (Multi-Link Copy + Cascading Move Submenu)</sub>
    </td>
  </tr>
</table>

- **One-Click Global Route Switching**: Ideal for services with WAN, LAN, mirror, or API console URLs. The topbar network menu detects multi-link entries automatically and lets you switch globally between `Default / 2nd / 3rd Link…` with persistent selection, a clear badge on non-default routes, and seamless fallback for single-link items.
- **Enhanced Context Menu**: Right-click any card to access its primary link (with custom short label) and all extra links with right-aligned one-click copy buttons, plus a cascading **Move to >** submenu for instant cross-group organization.

---

### 4) Clean Item Editor & 5-Source Icon Ecosystem

<table>
  <tr>
    <td width="50%" align="center">
      <sub>Tabbed Item Editor (Link / Icon / Note)</sub>
    </td>
    <td width="50%" align="center">
      <sub>5-Source Icon Center (Online Search, Offline Caching & Pixel Scaling)</sub>
    </td>
  </tr>
</table>

- **Structured Tabbed Modal**: Features an inline `Category > Group` selector and clean `Link / Icon / Note` tabs, with one-click domain prefix / domain / page title fetching, duplicate URL detection, unlimited extra links, and searchable multi-line notes up to `4,000` characters.
- **5-Source Offline Icon System**: Combines **Smart Site Favicon Discovery**, **igoutu Search**, **Iconify Search** (server-side batched & cached to prevent rate-limit broken icons), **Local Upload / URL**, and **Text Icons**. Selected online icons are cached locally with `±20px` pixel-level centering scale and background color customization.

---

### 5) Deep Appearance & Typography Customization

<table>
  <tr>
    <td width="50%" align="center">
      <sub>Appearance & Canvas (Global Radius, Transparency, Wallpaper & Numeric Precision)</sub>
    </td>
    <td width="50%" align="center">
      <sub>Topbar Title & Clock Styling (Independent Size, Color, Opacity & Bold Controls)</sub>
    </td>
  </tr>
</table>

- **Full Visual Control**: Tune global corner radius (`0–30px`), control transparency (`0%–100%`), wallpaper blur (up to `40px`), and light/dark overlays using sliders or direct numeric inputs, paired with a wide uploaded wallpaper gallery.
- **Fine-Grained Topbar & Layout Spacing**: Toggle the brand title and clock/date independently, customize font sizes, colors (with opacity), and bold weights individually, and dial in canvas width plus 8 spacing controls (margins, group gaps, and icon row/column gaps) to suit minimalist or high-density layouts.
- **Clean, Well-Organized Settings**: Dedicated views for Theme & Language, Detailed Settings, drag-to-sort Group Management, File Manager, Backup/Restore, inline password updates, and Account Management.

---

### 6) Asset Library & Delete Protection


- **Centralized Icon & Wallpaper Management**: Separate views for Icon Assets and Wallpapers with `All / In Use / Unused` status filters, filename/site search, and clean pagination.
- **Reference Guard & Batch Cleanup**: Tracks both icon cards and active desktop wallpapers in real time, locking referenced assets against accidental deletion while offering a confirmed one-click cleanup for unused files.

---

### 7) Smooth Trilingual UI, Synced Login & Native-Feel Mobile Experience

<table>
  <tr>
    <td width="50%" align="center">
      <sub>Light Login Page (Synced Public Wallpaper, Radius & Theme/Language Switch)</sub>
    </td>
    <td width="50%" align="center">
      <sub>Dark Login Page (Deep Graphite Translucent Card)</sub>
    </td>
  </tr>
</table>

<table>
  <tr>
    <td width="33.3%" align="center">
      <sub>Mobile Websites</sub>
    </td>
    <td width="33.3%" align="center">
      <sub>Symmetric Expanded Topbar</sub>
    </td>
    <td width="33.3%" align="center">
      <sub>Mobile Bookmarks</sub>
    </td>
  </tr>
</table>

- **Instant Trilingual Switching**: Native **Simplified Chinese, Traditional Chinese, and English** (follows system locale by default) — switching language in Settings applies immediately across the entire app without a page reload.
- **Polished Light & Dark Login**: Automatically inherits the panel's public wallpaper, theme mask, and global radius before sign-in, with built-in theme and language controls right on the login card.
- **Thoughtful Mobile Polish**: Compact topbar tools expand symmetrically into theme, network switch, settings, and collapse-all controls with staged tap-outside dismissal, paired with a balanced 4-column icon grid, touch long-press menus, and anti-zoom inputs.

---

### 8) Reliable Backup, Persistent Sessions & Full-Stack Security

- **Atomic Backup & Restore**: Full JSON export and `Append / Overwrite` import preserve group icons, descriptions, and display order. Overwrite import runs inside a single backend transaction with full validation and automatic rollback on failure.
- **Fast Loading & Persistent Sign-In**: On-demand code splitting, layout-matched skeletons that minimize flicker, strong `ETag` caching with automatic post-upgrade cache cleanup, and persistent login sessions that revoke immediately upon sign-out or password change.
- **Full-Stack Security**: `bcrypt` password hashing, IP + account brute-force rate limiting, strict SVG sanitization, SSRF protection, configurable trusted proxy allowlists, same-origin `iframe` isolation, and full security headers (`CSP`, `COOP`, `CORP`, `X-Frame-Options`, `Permissions-Policy`).

---

## 🐳 Docker Deployment (Recommended)

```bash
docker run -d --name xqu-panel --restart=unless-stopped \
  -p 3006:3006 \
  -v /root/xqu-data:/data \
  ghcr.io/kermit6060-png/xqu-panel:latest
```

> Note: `/root/xqu-data` persists `conf`, `database`, `uploads`, and `runtime`. Keep this volume for lossless upgrades. You can also deploy via [docker-compose.yml](./docker-compose.yml).

### Upgrade

```bash
docker pull ghcr.io/kermit6060-png/xqu-panel:latest
docker stop xqu-panel && docker rm xqu-panel
docker run -d --name xqu-panel --restart=unless-stopped \
  -p 3006:3006 \
  -v /root/xqu-data:/data \
  ghcr.io/kermit6060-png/xqu-panel:latest
```

> Tip: Customize the port via `-p 8080:3006` in bridge mode, or pass `-e XQU_PORT=8080` when using `--network host`.

---

## 🐧 Native Linux Deployment (Custom Port Supported)

Zero-dependency pure-Go static single binary (frontend assets embedded) for **Ubuntu / Debian / CentOS / Rocky / Fedora / Arch / Alpine / Armbian / PVE** across `amd64`, `arm64`, `armv7`, `386`, and `riscv64`.

```bash
# Interactive install (prompts for custom port & data directory; defaults to 3006 & /opt/xqu-panel)
curl -fsSL https://raw.githubusercontent.com/kermit6060-png/xqu-panel/main/scripts/install-linux.sh | sudo sh

# Non-interactive install with custom port & data directory
curl -fsSL https://raw.githubusercontent.com/kermit6060-png/xqu-panel/main/scripts/install-linux.sh | sudo sh -s -- --port 8080 --data-dir /opt/xqu-panel

# Change port anytime / Lossless upgrade / Uninstall (keeps data by default)
curl -fsSL https://raw.githubusercontent.com/kermit6060-png/xqu-panel/main/scripts/install-linux.sh | sudo sh -s -- --set-port 8888
curl -fsSL https://raw.githubusercontent.com/kermit6060-png/xqu-panel/main/scripts/install-linux.sh | sudo sh -s -- --upgrade
curl -fsSL https://raw.githubusercontent.com/kermit6060-png/xqu-panel/main/scripts/install-linux.sh | sudo sh -s -- --uninstall
```

---

## 📡 OpenWrt Router Deployment (procd + UCI + `.ipk` + LuCI)

Optimized for OpenWrt 21.02–24.10+ / Snapshot (`opkg` & `apk`), ImmortalWrt, and iStoreOS:
- Pure-Go `CGO_ENABLED=0` static binary compatible with OpenWrt musl libc;
- Flash-friendly: logs go to RAM ring buffer (`logread -e xqu-panel`) by default with zero local log file writes;
- Graceful `SIGTERM` shutdown with SQLite `WAL checkpoint(TRUNCATE)`.

```sh
# One-line install (recommended for OpenWrt 25.x apk and 21.02–24.10 opkg)
wget -qO /tmp/install-openwrt.sh https://raw.githubusercontent.com/kermit6060-png/xqu-panel/main/scripts/install-openwrt.sh
sh /tmp/install-openwrt.sh --port 8080 --data-dir /etc/xqu-panel

# Or install .ipk packages from GitHub Releases (OpenWrt 21.02–24.10 opkg)
opkg install xqu-panel_*_*.ipk luci-app-xqu-panel_*_all.ipk

# Change custom port via UCI (or in LuCI under Services -> X-Panel)
uci set xqu-panel.main.port='8080' && uci commit xqu-panel && /etc/init.d/xqu-panel restart
```

---

## ⚙️ CLI Flags & Environment Variables

Port precedence (highest to lowest): **`-port` > `XQU_PORT` > `conf/conf.ini` (`http_port`) > `3006`**.

| Flag | Env Var | Description | Default |
| :--- | :--- | :--- | :--- |
| `-port` | `XQU_PORT` | Custom HTTP listen port (1–65535) | `3006` (or `conf.ini`) |
| `-host` | `XQU_HOST` | Custom bind IP/host (e.g. `127.0.0.1`, `192.168.1.1`) | empty (all interfaces) |
| `-data-dir` | `XQU_DATA_DIR` | Data root storing `conf/`, `database/`, `uploads/`, `runtime/` | current working dir |
| `-web-dir` | `XQU_WEB_DIR` | Optional external frontend directory overriding embedded assets | `./web` or embedded |
| `-log-file` | `XQU_LOG_FILE` | Enable rotating file log (`false` = stdout only) | `true` (`false` in service units) |
| `-version` | — | Print version and architecture and exit | — |
| `-password-reset` | — | Reset first admin password (works with `-data-dir`) | — |

---

## 🔐 First Login

Open `http://[YOUR_SERVER_IP]:3006` in your browser:

- **Default Admin Username**: `admin`
- **Default Admin Password**: `admin`

> ⚠️ **Security Note**: Please change the default administrator password immediately after your first login under `System Apps → My Profile`.

---

## 📋 Documentation & Changelog

- [中文文档](./README.md)
- [English Documentation](./README_EN.md)

---

## 🏖️ Community & Ecosystem


---

## ❤️ Credits

- Built upon open-source [Sun-Panel v1.3.0](https://github.com/hslr-s/sun-panel) and [AnGe-Panel](https://github.com/liandu2024/AnGe-Panel) — huge thanks to both original authors!
- Online icon search powered by [igoutu.cn](https://igoutu.cn/icons) and [Iconify](https://iconify.design/).

---

[![Star History Chart](https://api.star-history.com/svg?repos=kermit6060-png/xqu-panel&type=Date)](https://star-history.com/#kermit6060-png/xqu-panel&Date)
