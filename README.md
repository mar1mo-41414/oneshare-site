# OneShare-Site

すでに手元にあるファイルに、期間限定 (24時間) の直リンク URL を発行して一時公開する
CLI + HTTP サーバーです。

発行されるのは単純な直リンクで、ログインもJavaScriptも介さず **HTTP GET 一発**で
ファイルを取得できます。ブラウザはもちろん、`curl` / `wget`、あるいはブラウザを持たない
組み込み機器やスクリプトのような低機能な HTTP クライアントからでもそのまま取得可能です。

## 特徴

- 既存ファイルをコピー・移動せずに、そのまま期間限定URLで共有できる
- URLはランダムトークンのみで完結する直リンク(追加のログイン・APIキー等は不要)
- 24時間で自動失効。失効/`revoke`で消えるのは**トークンレコードのみ**で、実ファイルは
  一切削除しない
- `share list` で共有中ファイルの絶対パス一覧、`share revoke <id>` で期限を待たずに
  即時失効できる

## ビルド

```bash
go build -o ~/.local/bin/share ./cmd/share
go build -o ~/.local/bin/oneshare-server ./cmd/oneshare-server
```

## 使い方

```bash
share --base-url https://share.example.com ./video.mp4
# => https://share.example.com/dl/<uuid>/video.mp4
# => id: 1                         (stderr, revoke時に使う番号)
# => expires: 2026-08-27T01:10:07Z (stderr)
```

`--base-url` を省略した場合は `ONESHARE_BASE_URL` 環境変数を見る。どちらも無い場合は
`/dl/<token>/<filename>` のみ表示される(サーバー側の外部URLはCLIからは分からないため)。

有効期限はデフォルト24時間だが、`--expire` で `1h` / `10m` / `90s` のように変更できる
(Goの`time.ParseDuration`形式)。

トークンはデフォルトでUUID v4(36文字)だが、`--short` を付けると10文字のランダムな
英数字(base62、約59.5ビットのエントロピー)になり、URLがその分短くなる。

```bash
share --short --base-url https://share.example.com ./video.mp4
# => https://share.example.com/dl/1Ho6v290ST/video.mp4
```

URL末尾に元のファイル名が入っているのは飾りではなく実用上の理由がある。`wget` は
`Content-Disposition` ヘッダを標準では見ず、URLの最後のパス部分をそのまま保存ファイル名に
するため、ファイル名をURLに含めておくことで `wget URL` を追加オプション無しでそのまま
実行しても正しいファイル名で保存される(`/dl/<token>` だけの旧形式URLも引き続き有効)。

### 共有中の一覧・URLの再表示・即時失効

```bash
share list
# ID  EXPIRES                  PATH                    TOKEN
# 1   2026-08-27 10:24:56 JST  /home/user/video.mp4    fc4e940d-...

share show 1 --base-url https://share.example.com
# => https://share.example.com/dl/fc4e940d-.../video.mp4

share revoke 1
# => revoked id 1
```

- `list` は失効済みのものは表示しない(絶対パスで表示)
- `show <id>` は`list`のIDを指定してURLだけを再表示する(発行時の出力をもう一度見たい時に)
- `revoke <id>` は24時間を待たずに即座にトークンレコードのみ削除する。実ファイルには触れない
- `--db` / `--base-url` はどのサブコマンドでも位置引数の前後どちらに書いても良い

## サーバーの起動

```bash
ONESHARE_ADDR=0.0.0.0:8787 oneshare-server
```

リバースプロキシ配下に置く場合や、ローカルの systemd (`--user`) サービスとして常駐させる
場合の詳細は [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) を参照してください。

---

最新のWebページやJavaScriptを処理できないデバイスやアプリケーションを含め、シンプルな
HTTPクライアントで動作するように設計されています。
