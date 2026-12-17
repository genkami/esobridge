## Brainfuck 製 HTTP サーバーで esobridge 公式サイトを配信する

Status: CLOSED

サイトを開くこと自体が esobridge の実演になるよう、既存の examples/httpd/brainfuck/httpd.bf を出発点にする。[性能改善](0001-httpd-performance.md)と並行して準備できる。

### 説明ページ

- esobridge の目的、ランタイムの構成、標準入出力上のプロトコルを説明する。閲覧中のページを例に、接続の受け付けからファイルの読み取り、応答の送信までを実際の通信例で追えるようにする。
- Brainfuck と Whitespace のサンプル、サイト自身のソース、ローカルでの起動手順、性能測定結果へのリンクを載せる。

### ゴール — SQLite ファイルを Brainfuck で直接読み書きする TODO リスト

- Brainfuck ゲストが HTTP リクエストに応じて項目の一覧、追加、完了切り替え、削除を行う。レコードの解釈からページの再構築までゲスト内で実行し、既存の esobridge ファイル IO だけで永続化する。実行時に SQLite ライブラリ、sqlite3 コマンド、DB 操作を代行するサービスは使わない。
- サイトでは TODO を一件追加したときにファイルのどこがどう変わるかを図解し、対応する形式と制限を明記する。
- 訪問者ごとに DB を分け、入力のバイト数、件数、保存期間を制限する。表示時に HTML をエスケープし、DB と一時ファイルは静的ファイルの公開範囲外に置く。

### 対応する SQLite 形式

初期 DB は開発時に sqlite3 で生成してよい。次の固定スキーマだけを扱い、汎用 SQL エンジンの実装は対象外とする。

```sql
CREATE TABLE todos (
    id INTEGER PRIMARY KEY,
    title TEXT NOT NULL,
    completed INTEGER NOT NULL
);
```

- [SQLite ファイル形式](https://www.sqlite.org/fileformat.html)のうち、UTF-8、ページサイズ 4096 バイト、全 2 ページに限定する。1 ページ目は DB ヘッダーと sqlite_schema、2 ページ目は todos の単一リーフページとする。追加インデックス、オーバーフロー、WAL は扱わない。
- id は rowid から復元する。可変長整数とレコードの型情報を読み書きし、更新時はセルとポインタ配列を再構築して必要なヘッダーも更新する。
- 同じ DB への操作は直列化し、同一マウント内の一時ファイルに全体を書き終えてから rename で置き換える。容量超過、未対応形式、書き込み失敗時は元の DB を保持してエラーを返す。外部プロセスとの同時利用や電源断時の耐久性保証は対象外とする。

### 完了条件

- sqlite3 で作った対応形式のサンプルを HTTP 経由で一覧できる。空の DB からの追加、日本語のタイトル、完了切り替え、削除、容量超過も E2E テストで確認する。
- 各操作後の DB のコピーを本物の sqlite3 で開き、`SELECT id, title, completed FROM todos ORDER BY id;` が期待値と一致し、`PRAGMA integrity_check;` が `ok` を返す。容量超過時は元のファイルが変化しないことも確認する。
- TODO デモはブラウザの再読み込みとサーバーの再起動後もデータが残ることを確認する。

### 結果

`examples/site/site.bf` が公式サイトを配信する。ページは `examples/site/pages` の原稿から `make generate` (`internal/sitegen`) が生成し、`examples/site/www` にコミットしている。
「このページが届くまで」(`/trace.html`) はそのページ自身を配信したときの `--trace` の記録、TODO の解説 (`/sqlite.html`) はサーバーが HTTP 経由で書いた追加前後の DB のバイト差分、性能 (`/perf.html`) は `docs/perf/*.json` から生成する。生成し直しても同じ結果になることと、全ページとリンク先が本物のサーバーから 200 と正しい Content-Type で返ることをテストしている。
TODO の操作、日本語のタイトル、容量超過、sqlite3 による検証、再起動後の保持は `cmd/esobridge/site_test.go` の E2E テストで確認している。
サイトのサーバーの性能は [PERF.md](../PERF.md#サイトのサーバー) にある。静的ページは目標を満たすが、10 件の TODO 一覧は 769 req/s、p95 1.35 ms で、静的ページ用の目標には届かない。
