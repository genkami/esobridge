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
make generate   # examples/ の生成物 (.bf, .ws) を作り直す
make bench      # Brainfuck と Go の HTTP サーバーの性能を測る (docs/PERF.md)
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

## ディレクトリ構成

- `./docs/GOAL.md`: このプロジェクトのゴール。何を作ることを目的としているかを表します。通常は指示者により内容が与えられますが、必要に応じて実装者が内容を追加したり、詳細を補足してもよいです。
- `./docs/SPEC.md`: アプリケーションの外部仕様(実装予定のAPIや、期待している振る舞いなど)。通常は実装者が書いてください。
- `./docs/ARCH.md`: アプリケーションのアーキテクチャに関するドキュメント。通常は実装者が書いてください。
- `./docs/PERF.md`: Brainfuck 製 HTTP サーバーの性能測定の方法と結果。試行の記録は `./docs/perf/`。
- `./docs/issues/<ISSUE_NUMBER>-<ISSUE_SLUG>.md`: GOAL 本体とは異なる、解決すべき問題が書かれています。指示者の指示に従って作成、解決、クローズを行なってください。
- `./cmd/`: CLI (`esobridge`, `brainfuck`, `whitespace`)。
- `./protocol/`: ワイヤプロトコルの定義とコーデック。
- `./host/`: ランタイム本体。
- `./guest/`: Go 製ゲスト向け SDK。
- `./internal/`: インタプリタ、デモのジェネレータ、テスト用ヘルパー。
- `./examples/`: デモ。
- `./bench/`: HTTP サーバーデモの性能測定ツール (`make bench`)。
