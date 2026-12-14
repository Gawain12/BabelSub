# BabelSub

BabelSub 是一个专为语言学习（如看原声日影、美剧学外语）设计的双语字幕处理工具。

写这个工具的初衷是因为自己在 Infuse / Emby 看外语片时，经常找不到舒服的双语字幕：
- 播放器内置刮削下的外挂字幕经常和原盘帧率对不上，时间轴越播越偏；
- 网盘（如 115 / CloudDrive2）直接全盘扫描极易触发限流风控；
- 学习外语时需要原声语言在上、中文在下，但很多现成双语字幕排版字体要么巨大遮挡屏幕，要么比例不合适。

BabelSub 通过对接 Emby / Jellyfin / Plex 的 API 快速读取库内影片信息（无需扫盘），自动获取或导入现有单语字幕，利用 `ffsubsync` 以前期原声字幕（或音频）为基准将中文字幕对齐，最后拼合成标准排版的双语 ASS 字幕写回目录。

> **关于字幕内容的说明**：  
> 本工具仅负责字幕时间轴的对齐、缝合与排版输出，字幕文本内容均来自公开网络源或原盘自带轨。字幕本身的翻译质量取决于原作者或抓取源，工具本身不做翻译背书，仅供语言学习参考。

---

## 功能特性

- **零扫盘**：仅通过 Emby/Jellyfin/Plex API 读取电影信息，不遍历挂载盘文件树，避免 115 / 网盘限流。
- **自动对轴**：基于 `ffsubsync`，用原语言字幕作为黄金参考基准，自动修正中文字幕的偏移和帧率拉伸。
- **正常排版**：固定 1080p 画布基准（`PlayResX: 1920` / `PlayResY: 1080`），原语言大字、中文微缩居下，适配 Infuse 等播放器。
- **即时刷新**：生成 `.zh-ja.ass` / `.zh-en.ass` 写回电影目录后，调用 API 通知媒体库局部刷新，Infuse 打开即可选择。
- **直接处理 MKV / MP4**：用 ffprobe 读取内嵌音轨与字幕轨（STRM 指向的直链也只读文件头），可直接用内嵌文本字幕轨制作双语字幕，无需媒体服务器。
- **自带 Web 界面**：媒体库分页浏览、在线检索字幕、选择字幕来源后一键制作，任务在后台排队执行；也可以浏览本机文件夹处理本地视频。

![BabelSub Web 控制台](docs/web_preview.png)

---

## 依赖要求

- **ffmpeg / ffprobe** (用于读取媒体轨道、提取内嵌字幕或音频对轴，请确保在系统 PATH 中或在设置中指定)
- 若使用下方的预编译全功能包，**无需**安装 Python 与 ffsubsync（已内置封装独立的对轴引擎）。

---

## 安装使用

### 方式一：下载开箱即用全功能包（推荐）
直接在 [Releases](https://github.com/Gawain12/BabelSub/releases) 页面下载对应系统的压缩包：
- `babelsub-darwin-arm64.tar.gz` (macOS Apple Silicon)
- `babelsub-linux-amd64.tar.gz` (Linux x86_64)
- `babelsub-linux-arm64.tar.gz` (Linux ARM64)
- `babelsub-windows-amd64.zip` (Windows x64)

压缩包内已打包好 `babelsub` 与独立的 `ffsubsync` 可执行程序，解压后即可直接使用，免除任何 Python 环境配置。

- **仍需自行安装 ffmpeg**（读取 MKV 轨道、转换 ASS/VTT 字幕时使用）：macOS `brew install ffmpeg`，Debian/Ubuntu `apt install ffmpeg`，Windows 可用 `winget install ffmpeg`。
- **macOS 首次运行**：程序未经 Apple 公证，浏览器下载后会被系统拦截，解压后在该目录执行一次：
  ```bash
  xattr -dr com.apple.quarantine babelsub ffsubsync
  ```

### 方式二：一键脚本（macOS / Linux）
```bash
./scripts/install.sh
```

### 方式三：手动编译
```bash
# 1. 准备 Python 虚拟环境并安装 ffsubsync
python3 -m venv ~/.config/babelsub/venv
~/.config/babelsub/venv/bin/pip install ffsubsync

# 2. 编译二进制
go mod tidy
go build -o bin/babelsub ./cmd/babelsub
```

---

## 使用指南

### 1. 配置服务器（初次使用）
配置你的媒体服务器连接，信息会保存在 `~/.config/babelsub/config.yaml`：
```bash
# Emby 示例
./bin/babelsub config --type emby --host http://192.168.1.100:8096 --token YOUR_API_KEY

# Plex 示例
./bin/babelsub config --type plex --host http://192.168.1.81:32400 --token YOUR_PLEX_TOKEN
```

### 2. 扫描库内电影
```bash
# 查看所有日语原声电影
./bin/babelsub scan --lang ja

# 仅列出尚未制作双语字幕的电影
./bin/babelsub scan --lang ja --missing-only
```

### 3. 一键自动制作（推荐）
```bash
./bin/babelsub auto 无可奈何                 # 片名、"片名 年份" 或媒体库 ID，可一次给多个
./bin/babelsub auto 109107 163023 --out-dir ./subs --report r.jsonl
```
不需要挑选字幕，流程如下：
0. **确定原语**：视频有音轨语言标签时直接采用。没有标签时（如 .strm），先从原名、文件名和出品国推断，再用 Wikidata 记载的原始语言核对。整个片库只需批量查询一次，结果缓存在本机。多语种影片优先取出品国或原名对应的语言。媒体库列表、语种筛选和自动制作都用同一个判断。
1. **收集候选**：视频内的文字字幕轨（原语 / 中文），加上各在线字幕源。机翻字幕（OpenSubtitles 标注的机翻、SubtitleCat 的非英语文件）一律不用。
2. **逐个校验**：按内容识别语言（防止标错语言）、简繁和是否为 SDH；对照片长检查是否完整、是否来自加长版等其他剪辑。转换损坏的文件（正文混有时间码、起点被取整到整秒）也会排除。
3. **对齐画面**：只要视频里有任何一条文字字幕轨，下载的字幕都先对齐到它，并核对能否对上，对不上说明版本不同。
4. **合成与核对**：按质量从高到低组合，满足两项条件才输出：配对率 ≥ 90%，且「起点吻合」≥ 50%（两边句子的起点相差在 0.5 秒内，用来排除不是同一部片却碰巧重叠很多的字幕）。不合格就换下一组。服务器提取超时的字幕轨会记住 7 天，期间排到最后再试。
5. 实在找不到时，**说明原因**（例如「找不到可用的韩语字幕」），并列出需要手动下载的页面（如 SubHD）。

Web 控制台影片详情里的「一键自动制作」使用同一套逻辑。

### 4. 检索公开字幕（手动挑选）
```bash
./bin/babelsub fetch --query "Swing Girls" --lang ja
```

#### 字幕源与 API Key（每位用户自行免费申请）

Key 只保存在你本机的 `~/.config/babelsub/config.yaml`（权限 0600），请勿与他人共用——额度按账号和 IP 计算。

| 字幕源 | 是否需要 Key | 适合用途 | 申请方式 |
|---|---|---|---|
| **OpenSubtitles** | 需要（免费） | 人工上传的**原语字幕**最全（法/日/英…），适合作上层 | 注册 [opensubtitles.com](https://www.opensubtitles.com) → 右上角头像 → **API consumers** → **New consumer**，复制 API Key。[申请页](https://www.opensubtitles.com/consumers) |
| **ASSRT 射手网** | 需要（免费） | 字幕组**中文字幕**，常含中外双语，适合作下层 | 注册 [assrt.net](https://assrt.net) → 用户面板中查看 API 密钥（Token）。[API 文档](https://assrt.net/api/doc)；每分钟 20 次请求 |
| **SubHD** | 不需要 | 中文字幕最全（含大量新片、字幕组精校） | 只提供**搜索**：结果给出网页链接，下载需在网页上微信扫码验证，下载后用 `--in <文件>` 合成 |
| **SubtitleCat** | 不需要 | 覆盖面广，作兜底 | 无需申请。注意：每部片只有一份原始上传，其余语种均为**机器翻译** |
| 视频内嵌字幕轨 | 不需要 | 蓝光 Remux / WEB-DL 自带的文字字幕 | `babelsub probe` 查看，`merge --ref-track/--in-track` 使用（PGS 图片字幕不可用）。视频在网盘/STRM 上时由 Emby/Jellyfin 在服务器端提取，比本机拉取整个文件快得多 |

填写方式（二选一）：

- Web：`babelsub web` → 设置 → 字幕源，填写后保存即可关闭服务；
- 直接编辑配置文件：

```yaml
providers:
    enable_opensubtitles: true
    opensubtitles_key: "你的 API Key"
    enable_assrt: true
    assrt_token: "你的 Token"
    enable_subtitlecat: true
```

配置后 `fetch` 会按 ASSRT → SubHD → OpenSubtitles → SubtitleCat 的顺序列出结果。推荐组合：原语字幕找 OpenSubtitles 或视频内嵌轨，中文字幕找射手网 / SubHD，SubtitleCat 兜底。

用 `--movie <片名>` 时会带上媒体库里的 TMDB/IMDb ID 精确检索，并自动过滤年份不符的结果（如重拍片的旧版本）；重名片可写成 `--movie "西线无战事 2022"`。

> 字幕服务部分由 [assrt.net](https://assrt.net) 与 [OpenSubtitles](https://www.opensubtitles.com) 提供。

### 5. 查看视频内的轨道
```bash
# 列出音轨、字幕轨（标明能否提取）以及同目录同名外挂字幕；也支持 http 直链
./bin/babelsub probe ~/Movies/Swing.Girls.2004.mkv
```

### 6. 对轴并合并双语字幕
字幕来源可以是 `.srt / .ass / .ssa / .vtt` 文件、URL，或视频里的内嵌文本字幕轨：
```bash
# 两个字幕文件：以原语字幕为基准对齐中文字幕
./bin/babelsub merge --ref ja.srt --in zh.ass --out movie.zh-ja.ass

# 直接用 MKV 里的两条内嵌轨道（同一文件内默认不对轴），输出到视频旁 movie.zh-ja.ass
./bin/babelsub merge --media movie.mkv --ref-track 2 --in-track 3

# 两条外部字幕都不同步时，以视频音轨为基准对轴
./bin/babelsub merge --media movie.mkv --ref ja.srt --in zh.srt --sync video
```

### 7. Web 控制台
```bash
./bin/babelsub web --port 18980        # 仅本机使用可加 --listen 127.0.0.1；Ctrl+C 停止
```
浏览器打开 `http://localhost:18980`：
- **媒体库**：按语种 / 状态 / 关键词筛选，分页浏览；点开影片可查看文件位置与轨道、用 ffprobe 读取直链轨道、检索在线字幕，并选择上下两条字幕来源制作双语字幕。
- **本地文件**：浏览本机文件夹（只读取当前这一层目录），选择视频后自动读取内嵌轨道和同名外挂字幕；不选视频也可以直接合并两个字幕文件。
- **任务**：查看排队 / 进行中 / 已完成的任务、日志，下载生成的 ASS。
- **设置**：服务器、默认语种、路径映射、字幕样式（带预览）、ffmpeg / ffsubsync 路径。

### 路径映射
媒体服务器里的路径（如 `/Movies/...`）在本机通常挂载在别处。配置映射后，BabelSub 才能把字幕写回影片目录并通知媒体库刷新；未配置时可以选择「仅生成，下载到本机」。
```bash
./bin/babelsub config --type emby --host http://192.168.1.100:8096 --token KEY --map /Movies=/Volumes/CloudDrive/115/Movies
```

---

## 配置文件示例

文件路径：`~/.config/babelsub/config.yaml`

```yaml
server:
  type: emby                    # emby / jellyfin / plex
  host: http://192.168.1.100:8096
  token: your_api_key_here

styling:
  play_res_x: 1920              # 1080p 画布宽度
  play_res_y: 1080              # 1080p 画布高度
  font_name: Arial              # 原语字体；保持 Arial 时按文字自动选（日文 Hiragino Sans / 韩文 Apple SD Gothic Neo）
  # secondary_font_name: Hiragino Sans GB  # 中文字体，留空即此默认（PingFang SC 在 IINA/mpv 中无法被找到，会显示方框）
  primary_font_size: 62         # 上层主语言字号 (1080p 画布)
  secondary_font_size: 52       # 下层中文字号；汉字视觉偏大，约为主字号 0.85 倍最协调
  primary_color: "&H00FFFFFF"   # 白色
  secondary_color: "&H00D0FFFF" # 淡金/淡黄
  margin_v: 40                  # 底部边距

language:
  target_audio: ja              # 默认筛选的原声音轨
  native_sub: zh                # 默认母语字幕语言

ffsubsync_bin: ffsubsync        # 可指定绝对路径，如 ~/.config/babelsub/venv/bin/ffsubsync
ffmpeg_bin: ""                  # 留空自动查找
ffprobe_bin: ""

path_mappings:                  # 服务器路径前缀 -> 本机路径前缀
  - from: /Movies
    to: /Volumes/CloudDrive/115/Movies
```

---

## License

[MIT](LICENSE)
