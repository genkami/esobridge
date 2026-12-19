# esobridge

Esobridge は、 Brainfuck などの esolang に対する WASI のようなランタイムです。

標準入出力しか持たない言語で書かれたプログラムが、標準出力にリクエストを書き、標準入力からレスポンスを読むことで、
ファイル IO やネットワーク IO を行えるようにします。

```
$ esobridge run -- brainfuck run examples/hello/hello.bf
Hello, World!
```

## ビルドとテスト

Go 1.25 以降が必要です (外部モジュールへの依存はありません)。対応 OS は Unix 系です。

```
make build      # ./bin に esobridge, brainfuck, whitespace, httpd-go を作る
make test       # 全テスト (実バイナリを使った E2E テストを含む)
make generate   # examples/ の生成物 (.bf, .ws と公式サイトのページ) を作り直す
make bench      # HTTP サーバーとサイトのサーバーの性能を測る (docs/PERF.md)
```

## デモ: esolang 製 HTTP サーバー

`examples/www` を配信する静的ファイルサーバーを、Brainfuck / Whitespace / Go の 3 通りで実装しています。

```
make build

# Brainfuck
bin/esobridge run --dir examples/www:/:ro --allow-listen 127.0.0.1:8080 --arg 127.0.0.1:8080 -- \
    bin/brainfuck run examples/httpd/brainfuck/httpd.bf

# Whitespace
bin/esobridge run --dir examples/www:/:ro --allow-listen 127.0.0.1:8080 --arg 127.0.0.1:8080 -- \
    bin/whitespace run examples/httpd/whitespace/httpd.ws

# Go
bin/esobridge run --dir examples/www:/:ro --allow-listen 127.0.0.1:8080 --arg 127.0.0.1:8080 -- \
    bin/httpd-go
```

別の端末から `curl -i http://127.0.0.1:8080/` でアクセスできます。
`--trace` を付けると、ゲストが発行したすべての呼び出しが標準エラー出力に記録されます。

ゲストに与える権限はすべてフラグで明示します。上の例では、ゲストから見えるファイルは読み取り専用の `examples/www` だけで、
ネットワークは `127.0.0.1:8080` での待ち受けだけが許可されます。

| ファイル | 内容 |
| --- | --- |
| `examples/hello/hello.bf`, `hello.wsa` / `hello.ws` | Hello World |
| `examples/httpd/brainfuck/httpd.bf` | Brainfuck 製 HTTP サーバー (`internal/demo` のジェネレータが生成) |
| `examples/httpd/whitespace/httpd.wsa` / `httpd.ws` | Whitespace 製 HTTP サーバー (アセンブリとそのアセンブル結果) |
| `examples/httpd/go/main.go` | Go 製 HTTP サーバー (`guest` SDK を使用) |
| `examples/site/site.bf` | 公式サイトのサーバー (`internal/demo` のジェネレータが生成) |
| `examples/site/pages/` | 公式サイトのページの原稿 (`internal/sitegen` が `examples/site/www` を生成) |

## デモ: Brainfuck 製の公式サイト

`examples/site/site.bf` は esobridge の公式サイトを配信する Brainfuck 製の HTTP サーバーです。
静的なページに加えて、SQLite のファイルを Brainfuck が直接読み書きする TODO リスト (`/todo/`) を提供します。

```
make build
mkdir -p /tmp/esobridge-data
bin/esobridge run \
    --dir examples/site/www:/www:ro \
    --dir examples/site/template:/template:ro \
    --dir /tmp/esobridge-data:/data \
    --allow-listen 127.0.0.1:8080 --arg 127.0.0.1:8080 -- \
    bin/brainfuck run examples/site/site.bf
```

ブラウザで `http://127.0.0.1:8080/` を開きます。`/tmp/esobridge-data` には訪問者ごとの TODO の DB が置かれます。

サイトは 3 ページです。見た目は、グリッチの入ったブラウン管の中でワイヤフレームが動いている画面です。

| パス | 内容 |
| --- | --- |
| `/` | このページ自体を Brainfuck が配信していること (`site.bf` の大きさと抜粋)、esobridge の仕組み (ランタイム、権限、プロトコル)、読む価値のあるソース |
| `/interpreter.html` | Brainfuck インタプリタ (保証する動作、どう書くと速くなるか、Go との性能比較) |
| `/todo/` | TODO デモ (Brainfuck が SQLite のファイルを直接読み書きする) |

`examples/site/www` は生成物です。直接編集せず、原稿 (`examples/site/pages`) を変えてから `make generate` を実行してください。
`site.bf` の数字と抜粋、性能の表、背景で回る多面体 (`wire.svg`) は、生成のたびにコミット済みの `site.bf`、`docs/perf/final.json`、ジェネレータから作ります。

## ディレクトリ構成

- `./docs/GOAL.md`: このプロジェクトのゴール。何を作ることを目的としているかを表します。通常は指示者により内容が与えられますが、必要に応じて実装者が内容を追加したり、詳細を補足してもよいです。
- `./docs/SPEC.md`: アプリケーションの外部仕様(実装予定のAPIや、期待している振る舞いなど)。通常は実装者が書いてください。
- `./docs/ARCH.md`: アプリケーションのアーキテクチャに関するドキュメント。通常は実装者が書いてください。
- `./docs/PERF.md`: Brainfuck 製 HTTP サーバーとサイトのサーバーの性能測定の方法と結果。結果の JSON と試行の記録は `./docs/perf/`。
- `./docs/issues/<ISSUE_NUMBER>-<ISSUE_SLUG>.md`: GOAL 本体とは異なる、解決すべき問題が書かれています。指示者の指示に従って作成、解決、クローズを行なってください。
- `./cmd/`: CLI (`esobridge`, `brainfuck`, `whitespace`)。
- `./protocol/`: ワイヤプロトコルの定義とコーデック。
- `./host/`: ランタイム本体。
- `./guest/`: Go 製ゲスト向け SDK。
- `./internal/`: インタプリタ、デモのジェネレータ、テスト用ヘルパー。
- `./examples/`: デモ。
- `./bench/`: HTTP サーバーデモの性能測定ツール (`make bench`)。
