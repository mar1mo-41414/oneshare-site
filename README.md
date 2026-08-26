# OneShare-Site

marnux 上の既存ファイルを、期間限定 (24時間) のトークン付き URL で一時的に公開する
CLI + HTTP サーバー。実ファイルは一切コピー・削除せず、失効時に消えるのはトークン
レコードのみ。

## 構成

- `cmd/share` — トークンを発行する CLI
- `cmd/oneshare-server` — `/dl/<token>` でファイルを返す HTTP サーバー。10分ごとに
  期限切れトークンをDBから削除するが、ファイル本体には一切触れない
- `internal/store` — 両者が共有する SQLite (modernc.org/sqlite, pure Go / no cgo) 層

CLI とサーバーはデフォルトで同じ DB パス (`$XDG_DATA_HOME/oneshare/oneshare.db`,
通常は `~/.local/share/oneshare/oneshare.db`) を見るため、追加設定なしでそのまま
連携する。

## ビルド

```bash
go build -o ~/.local/bin/share ./cmd/share
go build -o ~/.local/bin/oneshare-server ./cmd/oneshare-server
```

## 使い方

```bash
share --base-url https://share.example.com ./video.mp4
# => https://share.example.com/dl/<uuid>
# => id: 1                        (stderr, revoke時に使う番号)
# => expires: 2026-08-27T01:10:07Z (stderr)
```

`--base-url` を省略した場合は `ONESHARE_BASE_URL` 環境変数を見る。どちらも無い場合は
`/dl/<token>` のみ表示される (サーバー側の外部URLはCLIからは分からないため)。

### 共有中の一覧・即時失効

```bash
share list
# ID  EXPIRES                  PATH                    TOKEN
# 1   2026-08-27 10:24:56 JST  /home/markun/video.mp4  fc4e940d-...

share revoke 1
# => revoked id 1
```

- `list` は失効済みのものは表示しない (絶対パスで表示)
- `revoke <id>` は24時間を待たずに即座にトークンレコードのみ削除する。実ファイルには触れない
- `--db` はどちらのサブコマンドでも位置引数の前後どちらに書いても良い

## サーバーの常駐 (systemd --user)

`/etc` や `/var` に触れず、ユーザーサービスとして動かす想定。

```bash
mkdir -p ~/.config/systemd/user
cp systemd/oneshare-server.service ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now oneshare-server
loginctl enable-linger "$USER"   # ログアウト後も常駐させる場合
```

環境変数:

- `ONESHARE_ADDR` — listen アドレス (デフォルト `127.0.0.1:8787`)。Pangolin (nux2, 同一LAN) から
  リバースプロキシする場合はLAN経由で到達できる必要があるため、`systemd/oneshare-server.service`
  では `0.0.0.0:8787` に上書きしている
- `ONESHARE_DB` — DB パスの明示指定 (省略時はデフォルトパス)

## 公開経路

nux2 の Pangolin から `marnux:8787` (上記 `ONESHARE_ADDR`) へリバースプロキシする
サブドメインを、実装後に手動で追加する。認証はトークンのみで追加認証なし。

## 設計メモ

- トークンは UUID v4。発行から24時間で失効
- 失効判定・クリーンアップは Go 側の `time.Now().UTC()` の unix epoch 比較のみで行い、
  SQLite の `CURRENT_TIMESTAMP` は使わない (タイムゾーン/フォーマット起因のズレを避けるため)
- クリーンアップは `DELETE FROM tokens WHERE expires_at <= ?` のみで、ファイルシステムには
  一切アクセスしない
