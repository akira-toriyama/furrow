# CLAUDE.md

この repo での作業（と、ツールとしての furrow そのもの）の手引き。

## この branch は `v12`（`main` に入れる前に、この節を消す）

furrow v12（schema v14）の統合ブランチ。flag day まで、`main` は v11 のままにする。

- **ここから build した furrow を、中央 board に使わない。** `upgrade --yes` を中央 board に打つと、ほかの
  セッションが board を読めなくなる。動作の確認は、使い捨ての board か、`FURROW_DIR` で指した写しで行う。
  task の操作は、PATH の `furrow`（`origin/main` の build）で行う。
- 破壊的変更の pull request は base を `v12` に、壊さない変更は `main` にする。`main` の変更は
  `git merge origin/main` で取り込み、`v12` を rebase しない（release notes は、merge された pull request の
  commit から作る）。
- 作業は `origin/v12` から切った worktree で行い、主の checkout は `main` のままにする。
- tag は切らない: release と flag day は 1 回だけである。
- schema は v14 に上げてある。もう上げず、shard の変更は v14 に足す。手順は
  `TestUpgradeTurnsTheV13BoardIntoTheFrozenBoard` の doc comment にある。

## Claude Code へ — 連携の契約（最初に読む）

furrow 自身の task は、**共有の central board**（private な `akira-toriyama/projects` repo）にある。
この repo には意図して**ローカルの `.furrow/` を置いていない**ので、ここで実行した `furrow` のコマンドは、
user-level の設定を通してその board に解決される。

- 正規のコマンド:
  `furrow add|ls|show|next|brief|revisit|search|stats|board|doctor|edit|note|reconcile|attach|done|move|set|check|epic|sync|apply|archive|unarchive|rm|tidy|upgrade|lint|config|init|schema|version|vocab`。
  **`furrow brief [--json]`** は、セッションの開始時に読むもの（`next -r` → `show <id>` を 1 つのプロセスで行う。
  git には決して触らない）。共有の board では `furrow sync && furrow brief` で状況をつかみ、読む前と書いた後に
  `furrow sync` を実行する。
- **`furrow --help` が契約である**（`internal/cli/root.go` にある `newRootCmd` の `Long`）。契約が扱うのは、所有される
  shard と自由な body、エラーの envelope、JSON の cardinality、`board-busy`、破壊的な操作の preview、schema の関門の
  kind。エラーの分岐は `kind` と `retryable` で行い、メッセージや exit code では決して行わない。1 つの場面だけが要る規則は、そのコマンドの
  help にあり、root の help がそのコマンドを名指す（flag day の順序は `furrow upgrade --help`）。各コマンド自身の契約は
  `furrow <cmd> --help` にある。このファイルが持つのは、furrow を**変更する**ときの規則だけ。
- furrow は**既定で非対話**である。front-end（TUI の ridge）は別の repo で、furrow の CLI/JSON の契約を通して動かす。

## これは何か

furrow — GitHub Projects/Issues の代わりになるもの。clone でき、git-native で、プレーンテキストの task tracker。
store は、それが仕える repo の**中**に置くか（**repo-local board**）、外に置いて設定でたどり着く
（**central board**。そのため多くの repo を支えられる。task は自分の repo を first-class の `repos` field に持つ）。
この軸が **layout** で、`furrow board` はそれを `central` か `repo-local` と報告する。これと直交するのが
**mode** で、git の remote があり、ほかの書き手がいる board は **shared board**（既定。何も書かないことで宣言する）、
remote の無い 1 台の機械の上の board は `mode = "standalone"` を設定する。構造化されたメタデータは、
task ごとに 1 つの JSON の shard `.furrow/tasks/<id>.json` にあり（`epics/` も同じ。決定的で、機械が書く）、
board 全体の schema の版は `.furrow/meta.json`（`{"schema_version": 14}`）にある。長い文章は
`.furrow/bodies/<id>.md` にあり（手でも agent でも編集できる）、人間の設定は `.furrow/config.toml` にある。
cobra の CLI がこれを動かす。Go 製で、クロスプラットフォーム、brew/nix でパッケージしている。

## build と実行

```sh
go build ./...                          # compile (use GOTOOLCHAIN=local on Go 1.27+)
go test ./...                           # all packages
sh scripts/repin-vendorhash.sh            # after go.mod/go.sum/import change: re-derive flake.nix vendorHash (needs nix)
./run.sh ls --json                      # build + run a subcommand
```

## 検証（変更が効くことの確かめ方 — headless で実行できる）

```sh
sh scripts/check.sh   # the one command; its header says what it runs and
                      # what only CI runs (green here is NOT green CI).
                      # Run it before finishing.
```

- 書き込みの順を変えたら、`scripts/kill-writes.sh` も打つ。
- **決定性と drift** は、約束ではなくガードで守る。ガードの一覧は、docs/architecture.md の
  "How the invariant is guarded" にある（golden の round-trip、`TestShardFieldsGolden`、
  `TestFrozenBoardRoundTripsByteIdentical` — テスト対象のコードが書いていない唯一の fixture — と、single-path と
  schema-write の grep）。`check.sh` は、これに schema/config/docs の drift の diff を足す。
- **release の pipeline** は、すべての PR で実際に走る（`build.yml` の、syft を使う `--snapshot` build）。何を
  確かめるかは `scripts/check-release-artifacts.sh` の header が述べている。`goreleaser check` が検証するのは、
  設定の schema だけである。

## 正本への参照

振る舞いを足す前に調べ、用語をこれらに合わせる: [docs/architecture.md](docs/architecture.md)（層）、
[docs/glossary.md](docs/glossary.md)（言葉）、[docs/non-goals.md](docs/non-goals.md)（furrow がしないこと）。

## 自明でない制約 — 編集する前に読む

### 層の規則（背骨）
`internal/core` は**純粋**である（stdlib のみ — cobra も os も filepath も使わない）。
port（`Store`、`Clock`）は、**core の中で定義した** interface である。store を読み込み、そのファイルを書くパッケージは
`internal/store/fsstore` **だけ**で、`internal/store/memstore` はそのテスト用の in-memory の双子である。
`internal/cli` は唯一の presentation 層で、変更は `internal/app.App`（変更が通る唯一の funnel）を通して**だけ**行い、
store の port には決して直接触らない。TUI/GUI の front-end は repo の外にあり、これらのパッケージではなく CLI を
動かす。層をまたぐ必要が出たなら、port が欠けている — import を足さず、interface を足す。

### marshaller の経路は 1 つ — これを後退させない
永続化する値の encoder は `core.MarshalTask` / `MarshalEpic` / `MarshalMeta` **だけ**で、decoder は
`core.UnmarshalTask` / `UnmarshalEpic` / `UnmarshalMeta` だけである（`internal/core/marshal.go`、
`passthrough.go`）。永続化する型に対して、`json.Marshal`/`json.Unmarshal` をほかの場所で決して呼ばない。
アプリの書き込みが手の編集と 1 byte も違わないのは、この byte の作り方のおかげである。また、shard の未知の
トップレベルのキーを取り置き、次の書き込みがそれを壊さずに書き戻せるようにするのは、この decoder である
（**保持する ≠ 従う**: `lint` は `unknown-shard-key` を警告する）。規則が 2 つある。理由はコードの doc comment にあり、
どちらも、破ったコードを一度 ship してから見つけた。1 つ目: 「このキーは既知か」の判定は `strings.EqualFold` で行う（json 自身の
照合であって、小文字の集合ではない）。2 つ目: **`Task` に `MarshalJSON` メソッドを決して持たせない**（CLI の view が
`Task` を embed しているので、昇格したメソッドが、並んだすべての field を黙って空にする）。

### 凍結され、衝突しない id と、疎な priority
id（`t-k3m9p`）は**凍結**されている: 決して再利用せず、決して番号を振り直さない。id は**ランダム**で
（prefix + ランダムな Crockford-base32 の suffix、`[ids].width` 文字）、共有のカウンタ無しに手元で生成する。そのため、
別々の worktree から同時に `furrow add` しても衝突しない。使用中の id か archive 済みの id とまれにぶつかったときは、
アプリがやり直す。`lint` は、board と `archive/` をまたいで、重複をすべて指摘する。store の 2 つの実装はどちらも、
重複した id、空の id、path を名指す id を含む index の Save を**拒否する**。古い数字の id（`t-0042`）は
有効なままである。lane の中の順序は、
疎な整数の `priority`（10 刻み）で決まる。lane の間隔を振り直すのは、置く所に空いた数が無いときだけで、envelope の
`renumbered`（`set --before|--after`）か note で報告し、隣の task の `updated` は進めない。

### 設定
`.furrow/config.toml` の読み取りは **clamp-don't-reject** である: 未知のキーと範囲外の値は既定値に戻り、
`furrow lint` が出す警告になる。読むときは `internal/config` を通す。**唯一の書き手は `furrow config set`** で、
必要な箇所だけを書き換え、読み取りが寛容なのに対して**厳格**である（`furrow config set --help`）。ほかの
コマンドは読むだけで、例外は、新しいテンプレートを書く `init` と `config init` である。
出荷している section は `[lanes]`、`[epic]`、`[epic.lanes]`、`[next]`、`[priority]`、`[ids]`、`[archive]`、`[lint]`、`[due]`、`[start]`、`[revisit]`、key ごとの `[meta.<key>]` と、
トップレベルの `mode` と `default_repo` である。
注釈付きの正本の写しは、repo の root の `config.toml` である。`furrow init` は、これに PC の `[due].timezone` の
1 行だけを足して書き、check.sh が残りを 1 byte ずつ照合する。
ここの文章の一覧を信じず、それを読む。USER-LEVEL の設定は、機械ごとの `[[board]]` の項目を持つ（repo の root の
`config.global.toml` が、その注釈付きの写しである）。
**board 自身の `default_repo` は FALLBACK の scope である**（docs/architecture.md の "Scope vs store"）。checkout から
repo を導くのは、`internal/app` の仕事である。

### Schema
JSON Schema の源は `internal/schema.TaskV2` / `MetaV2` / `EpicV2` である（`furrow schema [task|meta|epic]`。CI が
`docs/schema/` と diff する）。struct を変えたら、schema の const、コミットしたファイル、golden を一緒に変える。
トップレベルの object は `additionalProperties: true` を宣言する（passthrough が未知のキーを書くため）。
`$defs.checklistItem` は `false` のままにする。
command の `--json` の schema（`furrow schema <command>`）は、view の struct から導く。view を変えたら、
`go test ./internal/cli -run TestReadSchemas -update-schemas` で `docs/schema/read/` を作り直す。

**shard の field を足すなら、既定の答えは BUMP である。** passthrough によって、古い binary は知らない field を
**保持する**が、それに**従う**わけではない（将来の `"blocked": true` は忠実に運ばれ、それでも task は `next` に
出てくる）。「操作を拒否する」と言えるのは `core.SchemaVersion` だけである。**`TestShardFieldsGolden`** は、形が
変われば必ず**失敗**し、上げるべき版を名指す。bump を省くのは、その field を読む query、sort、filter、lane の判断が
**1 つも無い**ときだけ — これに当たる field は、これまで 1 つも無い。形を受け入れるには、schema の const と
`docs/schema/` と同じ変更の中で、`-update-fields` と `-update-board`（凍結した board）を使う。新しい field は struct の
**末尾**に置く（古い binary は、未知のキーを最後に書き戻す）。

**版の関門は両側にあり、`core.SchemaVersion` は、この binary が書く版である — board が宣言する版ではない**。
より**新しい** board は `schema-too-new`（`core.CheckSchemaVersion`）、より**古い** board は、読み取り
（`core.CheckReadable`）でも書き込み（`core.CheckWritable`）でも `schema-upgrade-required` になる。この binary が
書かない schema を読むコードは無い — docs/architecture.md の "two-sided version gate"。そのため、**普通の書き込みは
`meta.json` の `schema_version` に決して触らない**（`fsstore.Save` が版を書き込むのは、新しい空の store だけ）。
`scripts/check-schema-write-guard.sh` が、これが崩れていないことを grep で確かめる（このガードのきっかけになった
2026-07-13 の障害は、docs/non-goals.md に記録がある）。**版を上げるのは `furrow upgrade` だけ**で、それは
**flag day** である。順序（release し、すべての pin を上げ、**その後で** upgrade する）は、docs/architecture.md の
"`furrow upgrade`" の節にある。`projects` の board と `akira-toriyama/furrow-usage-example` の**両方**で実行する
（README が後者を実例としてリンクしている。古いままだと、リンクをたどった読み手を拒否する）。
その repo の名前は、2026-12-12 まで `furrow-test` だった。

## 規約

- commit: gitmoji 駆動 — 文法は `glyph.toml` の `template`（release の semver を決めるのは、gitmoji ではなく
  sigil）。hook は `git config core.hooksPath scripts/hooks` で一度だけ有効にする。`scripts/hooks/commit-msg` は
  glyph が生成したスクリプトである（生成し直し、決して手で編集しない）。規約違反だけが commit を止める理由は、
  そのコメントにある: 権威は CI である。
  仕様: [CONTRIBUTING.md](https://github.com/akira-toriyama/.github/blob/main/CONTRIBUTING.md)。
- turn を終える前に、`go build ./...` と `go test ./...` が通らなければならない。
- Claude への指示を除いて、コミットする言語は英語だけである — **`README.ja.md` は無く、翻訳は保存しない**。これは
  fleet の [doc-consistency policy](https://github.com/akira-toriyama/.github/blob/main/docs/doc-consistency-policy.md)
  （English-only、code-first、reduction-first — 真実はコードと CLI にあり、docs はそれを指す）で、この repo はその参照
  実装である。[README.md](README.md) の読み手は Claude Code のセッションである。README は、binary も board もまだ無い
  ときに要ることと、どの `--help` も単独では言わないことを持つ。だから、コマンドの振る舞いは README ではなく、その
  `--help` に書く。ユーザーに見える変更では、README と docs/ の層（architecture/glossary/non-goals）をコードと一致
  させ、**同じ変更の中で docs/ の層を見渡して直す**: drift は、ちょうどガードの見ていないところに溜まる。見ている
  ガードは 4 つあり、何を守るかはそれぞれの header にある。
  [`scripts/check-readme-parity.sh`](scripts/check-readme-parity.sh) は、README の workflow の pin、literal と文章の
  両方の schema の版、Go の path の module major を見る。[`scripts/check-docs-vocab.sh`](scripts/check-docs-vocab.sh) も
  その 1 つである。`scripts/check-docs-budget.sh` は README を除く文書ごとの、`scripts/check-help-budget.sh` は
  `--help` ごとの分量の上限を見る。
  **閉じた語彙（コマンド、`[section]`、revisit の signal、`-q` の qualifier）に要素を足したら、
  `check-docs-vocab.sh` の claims の表が名指す文書の範囲にも列挙しなければならない。しなければ CI が失敗する。**
- README のコマンドの表は、`scripts/gen-command-table.sh` が**生成する**（手順はその header にある）: `internal/cli` の
  `Short`/flag を編集し、実行し直し、両方をコミットする — `commands:begin/end` の marker の間は、決して手で編集しない。
- **1 item = 1 PR**（squash）。docs は同じ PR の中で更新する。

## 参考資料

- clig.dev — CLI の設計の指針（2026-06-25 に確認）
- gitmoji.dev、glyph（gitmoji 駆動の lint/semver/notes）（2026-07-20 に確認）
- GoReleaser の homebrew_casks/nix（2026-06-25 に確認）
