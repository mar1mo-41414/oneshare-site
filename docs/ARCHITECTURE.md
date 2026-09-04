# アーキテクチャ

## 構成

- `cmd/share` — トークンを発行・一覧・失効する CLI
- `cmd/oneshare-server` — `/dl/<token>` でファイルを返す HTTP サーバー。10分ごとに
  期限切れトークンをDBから削除するが、ファイル本体には一切触れない
- `internal/store` — 両者が共有する SQLite (modernc.org/sqlite, pure Go / no cgo) 層

CLI とサーバーはデフォルトで同じ DB パス (`$XDG_DATA_HOME/oneshare/oneshare.db`,
通常は `~/.local/share/oneshare/oneshare.db`) を見るため、追加設定なしでそのまま
連携する。

## サーバーの常駐 (systemd --user)

システム全体の設定 (`/etc`, `/var` 配下) を変更せず、ユーザーサービスとして動かす
想定で `systemd/oneshare-server.service` を用意している。

```bash
mkdir -p ~/.config/systemd/user
cp systemd/oneshare-server.service ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now oneshare-server
loginctl enable-linger "$USER"   # ログアウト後も常駐させる場合
```

環境変数:

- `ONESHARE_ADDR` — listen アドレス (デフォルト `127.0.0.1:8787`)
- `ONESHARE_DB` — DB パスの明示指定 (省略時はデフォルトパス)

## リバースプロキシ配下に置く場合の注意

自宅サーバ上でこのサーバーを動かし、同一LAN内の別ホスト (Traefik / Caddy / Pangolin
などのリバースプロキシ) 経由で外部公開するような構成では、`ONESHARE_ADDR` を
`127.0.0.1` のままにしておくと、リバースプロキシ側からTCP接続できず `502 Bad Gateway`
になる。リバースプロキシが到達できるアドレス (`0.0.0.0:8787` など) に明示的にbindする
こと。

デバッグ時は、リバースプロキシを動かしているホストから直接
`curl http://192.168.x.x:<port>/dl/<token>` のようにLAN内で疎通確認すると、
「ルーティング自体が届いていないのか」「サーバーがループバックしか listen して
いないのか」を切り分けやすい。

認証はトークンのみで追加認証は行わない設計のため、公開経路 (サブドメイン等) の
リバースプロキシ設定は各自の環境に合わせて別途行うこと。

## 設計メモ

- トークンは UUID v4(122ビットのエントロピー)がデフォルト。発行から24時間で失効。
  `--short`を付けると`crypto/rand`ベースのbase62・10文字(約59.5ビット)になる。
  トークンは唯一の認証要素(追加ログイン等は無い設計)なので、短くする場合も
  総当たりが現実的に不可能な範囲(bit数)を維持することを優先している。
  `tokens.token`列は`UNIQUE`制約付きだが、10文字base62でも衝突確率は
  無視できるレベル(62^10通り)なのでリトライ処理はあえて入れていない
- 失効判定・クリーンアップは Go 側の `time.Now().UTC()` の unix epoch 比較のみで行い、
  SQLite の `CURRENT_TIMESTAMP` は使わない(タイムゾーン/フォーマット起因のズレを
  避けるため)
- クリーンアップは `DELETE FROM tokens WHERE expires_at <= ?` のみで、ファイル
  システムには一切アクセスしない
- `tokens` テーブルには `share revoke <id>` 用の短い autoincrement `id` を持たせている。
  `token` (UUID) が主キーだった旧スキーマのDBは、`store.Open()` 実行時に自動で
  マイグレーションされる
- URLは `/dl/<token>/<filename>` の形式で発行する(`filename` は表示上のみで、実際に
  認証に使うのは `token` のみ。`/dl/<token>` だけの旧形式URLも後方互換で引き続き有効)。
  `wget` は `Content-Disposition` を標準では見ず、URL最後のパス部分をそのまま保存
  ファイル名にするため、この形式にしておくと `wget` を追加オプション無しで実行しても
  正しいファイル名で保存できる。ただし `curl -O` はURLの当該部分をパーセントデコード
  せず**そのまま**使うため、ファイル名にスペース等を含む場合は `%20` のような
  エンコード後の文字列で保存される(スペースを含まないファイル名なら問題ない)
- 共有できるのは通常ファイル(`Mode().IsRegular()`)のみ。`share`(発行時)と
  `oneshare-server`(配信時、Openの**前**に`os.Stat`で確認)の両方でチェックしている。
  FIFOは`os.Open`が書き込み側の接続を待って**無期限にブロックする**ため
  (Goはブロッキングsyscallごとにスレッドを割くので、積み重なるとスレッド枯渇に
  つながる)、また`/dev/urandom`のようなデバイスファイルはEOFが来ないため、
  どちらも共有対象から除外する
- `share`は指定されたパスを`filepath.EvalSymlinks`で実体パスに解決してからDBに保存する。
  シンボリックリンクのパスをそのまま保存すると、共有後にリンク先を差し替えるだけで
  同じURL・同じトークンのまま配信内容がすり替わってしまう(実際に検証済み)。解決後の
  実体パスを保存することで、発行後にシンボリックリンクを差し替えても既存の共有には
  一切影響しない。なお、共有したい実ファイル自体に読み取り権限が無い場合は
  (`/etc/shadow`等)、`os.Open`が失敗し通常の404ルートに乗るだけで安全側に倒れる

## CLIの引数パースについての注意

Go標準の `flag` パッケージは、最初の非フラグ(位置)引数に出会うと、以降の引数を
すべて位置引数として扱ってしまう。そのため素朴に実装すると、たとえば
`share revoke 3 --db path` のように番号を先に書いた場合に `--db` を認識できず
壊れる。

このリポジトリでは `cmd/share/main.go` の `reorder()` で、`flag.Parse` に渡す前に
`--flag` / `--flag=value` トークンと位置引数を手動で並び替えることで、フラグを
位置引数の前後どちらに書いても動くようにしている。
