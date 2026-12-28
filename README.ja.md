# Linoa

**プライベートな通信を、連合の力で。**

Linoa はオープンソースの連合型メッセージング・コミュニティプラットフォームです。Discord のような使い勝手を持ちながら、誰でも自分のサーバーを運営でき、コミュニティはサーバーを越えて共有され、特定の企業が中央に座らない設計になっています。

**Studio NØSa** が開発し、**AGPL-3.0** ライセンスで公開します。

> **ステータス:** 実装初期段階（Phase 1 単一サーバー MVP 進行中）。仕様は Linoa Protocol v0.2 ドラフト、Go 参照サーバー（`server/`）と TypeScript Web クライアント（`client/`）を開発中です。

[English README](README.md) · **リポジトリ:** https://github.com/Linoa-pc/Linoa

---

## クイックスタート（セルフホスト）

必要なもの: Docker（Composeプラグイン込み）と、このサーバーを指すドメイン名。

```bash
git clone https://github.com/Linoa-pc/Linoa.git
cd Linoa
cp .env.example .env
# .env を編集: LINOA_SERVER_NAME と LINOA_CORS_ORIGIN を自分のドメインに変更
docker compose up -d --build
```

Caddyが同梱され、HTTPS証明書を自動取得します。`https://<ドメイン>` を開いて最初に登録したアカウントがサーバー管理者になります。データはDockerボリューム `linoa-data` に保存されます。

独自のリバースプロキシやCloudflare Tunnelを使う場合は、Linoaサーバーのみ起動して `127.0.0.1:8080` へ転送します:

```bash
docker compose up -d --build linoa
```

DNS、リバースプロキシ、TURN、SMTP、バックアップ、手動ビルドは[セルフホストガイド](https://linoa-pc.github.io/ja/docs/self-hosting)を参照してください。

---

## 設計原則（5つ）

1. **Decentralization** — 特定の企業や中央サーバーに依存しない。
2. **Privacy** — プライベートな通信を最優先する。
3. **Self-hosting** — 誰でも自分のサーバーを運営できる。
4. **Interoperability** — 異なるサーバー間で通信できる。
5. **Open Source** — プロトコルと実装をオープンにする。

## コンポーネント

| コンポーネント | 役割 |
|---|---|
| **Linoa Client** | デスクトップ / Web / モバイルクライアント。UI、ローカル暗号化、通知。 |
| **Linoa Server** | サーバー参照実装。認証、データ保存、権限管理。 |
| **Linoa Protocol** | 実装間共通の通信仕様。特定のサーバー実装に依存しない。 |
| **Linoa Federation** | サーバー間通信とイベント配送。 |
| **Linoa Voice** | 音声・映像通信（WebRTC ベース）。 |

## アーキテクチャ

Linoa は **Federated / Self-hosted** です。

- すべてのユーザーは **ホームサーバー** に所属します。
- コミュニティは **ホストサーバー** 上に存在し、他サーバーのユーザーは **リモートメンバー** として参加できます。ユーザーのホームサーバーは変わりません。
- 最初の連合モデルは **Host-based Federation** です。コミュニティの正本（設定・メンバーシップ・メッセージ）はホストサーバーが管理します。将来の **Distributed Community**（複数サーバーでの複製）へ拡張できるよう、プロトコルに余地を残しています。

```
      Alice @ Server A                Bob @ Server B          Carol @ Server C
            │                              │                        │
            └────────┐        ┌────────────┴────────────┐           │
                     ▼        │                         ▼           ▼
                 ┌─────────────────┐   Federation   ┌─────────────────┐
                 │   Server A      │◄──────────────►│   Server B / C  │
                 │ Community Host  │                │  Home Servers   │
                 │  !gaming        │                │                 │
                 └─────────────────┘                └─────────────────┘
```

ユーザーのホームサーバーは変わらない。コミュニティだけがサーバーを越えて共有される。

## 機能領域

| 領域 | 主な内容 |
|---|---|
| **Messaging** | 1対1・グループDM、テキスト、添付、リアクション、編集・削除、返信・スレッド、既読管理、タイピング、検索 |
| **Communities** | コミュニティ作成、テキストチャンネル、カテゴリ、メンバー管理、ロール・権限、招待リンク、プライベートチャンネル |
| **Federated Communities** | 参加サーバーを越えたメンバーシップ、連合チャンネル、リモート認証、コミュニティ単位の権限、越境モデレーション、発見、サーバー許可/拒否リスト、リモートロール管理 |
| **Voice & Video** | 音声通話、ビデオ通話、グループ通話、ボイスチャンネル、画面共有、マイク/スピーカー管理、TURN リレー |
| **Security & Privacy** | DM・グループDM の E2EE、セッション/デバイス管理、鍵管理、サーバー間認証、レート制限 |
| **Client** | デスクトップ、Web、モバイル、通知、マルチアカウント、複数サーバー接続、テーマ |

Linoa では **コミュニティの公開チャンネル**（server-trusted）と **プライベート DM**（E2EE）を別のセキュリティモデルとして設計します。詳細は [docs/spec/08-e2ee.md](docs/spec/08-e2ee.md) を参照してください。

## 仕様（Linoa Protocol v0.2）

仕様書は [`docs/spec/`](docs/spec/) にあります（本文は英語）。

| ドキュメント | 内容 |
|---|---|
| [00-overview.md](docs/spec/00-overview.md) | スコープ、用語、適合性、アーキテクチャ上の役割 |
| [01-identifiers-and-discovery.md](docs/spec/01-identifiers-and-discovery.md) | ハンドル、ID、WebFinger、サーバーディスクリプタ |
| [02-events.md](docs/spec/02-events.md) | イベント封筒、イベント種別、権限 |
| [03-authentication.md](docs/spec/03-authentication.md) | サーバー鍵、S2S リクエスト署名、クライアントセッション |
| [04-federation-api.md](docs/spec/04-federation-api.md) | 連合API、参加フロー、配送、添付 |
| [05-client-api.md](docs/spec/05-client-api.md) | クライアント ↔ ホームサーバー REST API |
| [06-gateway.md](docs/spec/06-gateway.md) | リアルタイム WebSocket ゲートウェイ |
| [07-sync-and-offline.md](docs/spec/07-sync-and-offline.md) | 順序付け、カーソル、オフライン同期、冪等性 |
| [08-e2ee.md](docs/spec/08-e2ee.md) | E2EE 信頼モデル、封筒、MLS プロファイル |
| [09-versioning-and-extensions.md](docs/spec/09-versioning-and-extensions.md) | バージョニング、機能ネゴシエーション、v2 拡張フック |
| [10-security-considerations.md](docs/spec/10-security-considerations.md) | 脅威モデルとセキュリティ要件 |

JSON Schema とサンプルは [`docs/spec/schemas/`](docs/spec/schemas/) と [`docs/spec/examples/`](docs/spec/examples/) にあります。

## リポジトリ構成

```
linoa/
├── docs/spec/          Linoa Protocol 仕様
├── server/             Linoa Server (Go) + Linoa Federation モジュール
├── client/             Linoa Client (TypeScript)
├── deploy/Caddyfile    Docker Compose用Caddy設定
├── Dockerfile          サーバー + Webクライアントのマルチステージビルド
├── docker-compose.yml  Linoaサーバー + Caddyのクイックスタート構成
├── .env.example        セルフホスト設定テンプレート
└── .github/workflows/  CI（サーバーテスト・クライアントビルド・Dockerビルド）
```

開発・結合テスト（複数サーバーのサンドボックス）は別ワークスペース `Linoa-test` で行います。

## 開発（Phase 1 MVP）

必要環境: Go 1.27+、Node.js 24+ / npm

サーバー起動（SQLite、開発モード）:

```bash
cd server
go run ./cmd/linoa-server -listen 127.0.0.1:8080 -server localhost:8080 -registration open
# 任意: ビルド済み Web クライアントを同じオリジンで配信
# go run ./cmd/linoa-server -listen 127.0.0.1:8080 -server linoa-test.studio-nosa.live -client-dir ../client/dist
```

サーバー署名鍵は履歴として `<data-dir>/server-keys.json` に永続保存されます。ローテーションは `-rotate-key`（旧鍵を `retired` にし、`linoa.key_transition.v1` の署名付きローテーション証明と25時間の移行期間を付与）、鍵の紛失・漏洩時は `-revoke-key`（アクティブ鍵を `revoked` にして `rotation_proof: null` の新しいルート鍵を生成。連合先は新しいフィンガープリントを手動で再信頼する必要があります）を使います。

`-server` のサーバー名は**初回起動時に `<data-dir>/server-identity.json` へ永久固定**されます。同じデータディレクトリを別の `-server` で再起動すると拒否されます（ハンドル・署名・連合の身元がすべてサーバー名に依存するため）。別名で運用するには新しいデータディレクトリを使ってください。Cloudflare Tunnel やリバースプロキシの背後で公開する場合は、待ち受けをループバックにしつつ `-server` に公開ホスト名（例: `linoa-test.studio-nosa.live`）を指定します。descriptor のエンドポイントは自動的に `https://` / `wss://` になります。

サーバー設定は環境変数でも指定できます（コンテナやサービス運用向け）: `LINOA_LISTEN`、`LINOA_SERVER_NAME`（または `LINOA_SERVER`）、`LINOA_DATA_DIR`、`LINOA_CLIENT_DIR`、`LINOA_DISPLAY_NAME`、`LINOA_REGISTRATION_MODE`（または `LINOA_REGISTRATION`）、`LINOA_CORS_ORIGIN`、`LINOA_TURN_URLS`、`LINOA_TURN_SECRET`、`LINOA_TURN_TTL`、および `LINOA_SMTP_*`、`LINOA_PUSH_RELAY_*`、`LINOA_WEBHOOKS_ALLOW_PRIVATE`。コマンドラインフラグを明示した場合はフラグが優先されます。

NAT越えの音声/ビデオ通話にはTURNを設定できます: `-turn-urls "stun:stun.example.org:3478,turn:turn.example.org:3478?transport=udp"`、`-turn-secret <coturn static-auth-secret>`、任意で `-turn-ttl 3600`（または環境変数 `LINOA_TURN_URLS` / `LINOA_TURN_SECRET` / `LINOA_TURN_TTL`）。認証済みクライアントは `GET /api/v1/voice/ice-servers` からSTUN URLとHMAC-SHA1の期限付きTURN認証情報を取得します。未設定時はビルド時の `VITE_ICE_SERVERS` / `VITE_STUN_URL` / `VITE_TURN_*` にフォールバックします。

Web クライアント起動:

```bash
cd client
npm install
npm run dev
# http://localhost:5173 を開き、サーバー URL に http://127.0.0.1:8080 を指定
```

テスト:

```bash
cd server && go test ./...
cd client && npm run build
```

### 3サーバー連合デモ（Linoa-test）

`../Linoa-test` に自己完結した連合サンドボックス（Server A ホスト、Server B、Server C）があります:

```bash
cd ../Linoa-test
node federation-demo.mjs        # A/B/C を起動して参加・メッセージ・redaction・退出デモを実行し後片付け
node start-servers.mjs --fresh  # :8081 :8082 :8083 で起動したままにして Web クライアントで操作
```

詳細は [Linoa-test/README.md](../Linoa-test/README.md) を参照。

実装済み: サーバー鍵と署名付き descriptor、WebFinger、登録/ログイン/リフレッシュ/ログアウト、ユーザー/デバイス、**最初のアカウントのサーバー管理者化と初回セットアップウィザード**、サーバー設定（名前・説明・登録ポリシー・公開ディレクトリ・任意のproof-of-work登録保護（単回使用SHA-256チャレンジ）・任意のSMTPメール確認（6桁コードと再送信））、**アカウントセキュリティ（パスワード変更・リカバリコード・パスワード復旧・TOTP MFA・ログイン時チャレンジ・アカウント削除）**、コミュニティ（設定更新・アイコン・オーナー移譲・削除）、チャンネル、ロール、メンバー管理（階層・timeout・kick/ban）、メッセージ/リアクション/編集/削除（検証可能な redaction）、**Idempotency-Key**、**招待コードと承認制参加**、**ファイル添付・ユーザーアバター（MediaRef + メディアプロキシ）**、既読状態、ディスカバリ、WebSocket ゲートウェイ（コミュニティストリーム + stub、チャンネル購読、typing、既読同期）、**Host-based Federation（リプレイ保護付き署名 S2S リクエスト、鍵継続性検証付き descriptor 発見、承認制を含むリモート参加/退出、origin 署名付きイベント投稿、inbox/outbox 配送、pull catch-up、可視性 stub、メンバー同期、添付ファイル連合、**リモート管理操作の転送（チャンネル・ロール・コミュニティ設定・モデレーションを参加サーバー上の権限者が実行すると、ホストが権限と階層を検証して正本イベント化）**）**、**添付ブロブの透過 gzip 圧縮**、**E2EE（MLS）リレープロファイル（ID 鍵、デバイス鍵・証明書、KeyPackage の公開/claim（冪等性・last-resort・レート制限）、会話ごとの sequencer による順序付け、不透明な暗号化封筒、リトライ付き fan-out 配信、デバイス単位 ack 付きメールボックス、DM ポリシー/リクエスト隔離/許可・ブロックリスト、デバイス失効時の掃除）**、**Linoa Voice シグナリング（ホスト権威のボイスルーム、ゲートウェイ `voice.*` 操作、サーバー間の join/leave/signal 連合リレー）**、返信・メンション・メッセージ検索・未読バッジ・ブラウザ通知・添付・招待/ハンドル参加・アカウントセキュリティ・コミュニティ設定・参加申請管理・ロール/権限管理・メンバーモデレーション（ロール割り当て・タイムアウト・キック・BAN）・チャンネル編集/カテゴリ・独立した `/admin` 管理ページ（システム・監査ページ: メトリクスダッシュボード・フィルタ付き監査ログ・サーバーバックアップZIPダウンロードを含む）・管理者セットアップ・**WebRTC 音声/ビデオ通話（メッシュ、通話/チャットの70:30分割レイアウト・通話画面の全画面表示・共有画面/ビデオタイルのクリック全画面、ミュート・退出・ビデオタイル・画面共有・発話インジケーター、任意でサーバー発行の期限付きTURN認証情報に対応、**MLSアプリケーションメッセージ内でシグナリングする1対1およびグループE2EE DM音声/ビデオ通話（メッシュ）**）、外観設定（ダーク/AMOLED/ライトテーマ・5種類のアクセントカラー・コンパクト表示密度）・画像添付のインライン表示＋ライトボックス（E2EE DMの復号画像含む）・通知音設定（なし/ソフト/チャイム/ピン・テスト再生）・通話のプッシュトゥトーク（ボタン＋Space）・参加者ごとの音量スライダー・3段階ノイズフィルター（オフ／標準: Web Audioハイパス・ノイズゲート・コンプレッサー／強力: RNNoise WASM、自動フォールバック付き）・マルチアカウント/マルチサーバー切替（保存済みアカウント一覧・クイック切替・アカウント追加/削除）、**E2EE DM（ts-mls による本物の MLS：ID 鍵/デバイス鍵・証明書、KeyPackage claim、Welcome/commit/アプリケーションメッセージ、DM UI、グループDM、メッセージリクエスト、DM ポリシー）**、**デバイス/セッション管理・E2EEデバイス検証UI・オフラインメッセージアウトボックス・E2EEグループメンバー変更（MLSによるメンバー追加/削除・デバイス削除と鍵ローテーション）・オフラインDMアウトボックス・**クライアント側暗号化DM添付（AES-GCMで暗号化した不透明ブロブをアップロードし、鍵・IVはMLS平文内のみで共有）**・**パスフレーズ暗号化E2EEバックアップ/復元（PBKDF2-SHA256 + AES-GCMの不透明ブロブをサーバー保存、複数端末での履歴復旧用）**・通知設定（コミュニティ単位/チャンネル単位/スレッド単位のすべて/メンションのみ/ミュート、サーバー同期＋Push wake配信のフィルタに反映、サイレント時間による通知音・ブラウザ通知・Push wakeの抑止とメンション時の通知許可設定）・編集後本文と添付ファイル名に対応したメッセージ検索・メッセージのピン留め（拡張イベント `x-linoa-pins.pinned`/`unpinned`、連合レプリカ対応、ピン一覧モーダルとメッセージへのジャンプ）・返信スレッド表示（`GET /api/v1/messages/{id}/thread`、スレッドモーダルと返信入力）・Web Push + UnifiedPush wake通知、APNs/FCMデバイストークン向けモバイルPushリレーブリッジ（本文なしwakeを運用者設定のHMAC署名付きHTTPリレーへ転送）・サーバー鍵履歴のローテーション/失効リカバリCLI・連合サーバーブロックリスト・**ホスト移行（管理者操作による freeze → `linoa.authority_accept.v1` → export/import → `community.authority_changed` → 旧ホストの `301 moved` → 参加サーバー切替、管理画面の移行ボタンとリトライ対応）**・**ユーザープロフィール（Account Security での表示名/自己紹介編集、メンバー一覧・メッセージ投稿者からのプロフィールモーダル、連合プロフィール/アバター代理取得 `GET /api/v1/users/{handle}`・`GET /api/v1/users/{handle}/avatar`・フェデレーション `GET /federation/v1/users/{localpart}` と `/avatar`、ホスト/リモートコミュニティへの `member.profile_updated` イベント配信、メッセージ・メンバー一覧・プロフィールでの実アバター画像表示）**・**コンテンツイベントに対するユーザーID鍵のactor署名（メッセージ送信・リアクション・編集・削除の意図に対するブラウザ互換JCS + Ed25519署名を、ホームサーバーとホストが検証し、正本イベントと連合に保持。クライアントに署名済みインジケーターを表示）**・**チャンネル／DM／スレッドごとの下書き保存、高度なメッセージ検索フィルタ（`from:`・`in:`・`has:attachment|image|video|audio`・`before:`・`after:`）、ユーザー別の保存済みメッセージ（ブックマーク）と保存済みメッセージモーダル、メッセージ転送（転送元表示付きで別チャンネルへコピー、添付ファイルも複製）、モデレーション通報（メッセージ通報・ホスト側の通報キュー・対応済み／却下／再オープン・連合先ホストへの通報転送）、受信Webhook（チャンネル別のシークレットURL・ホスト側での投稿実行とWebhook表示・連合経由の管理）、送信Webhook（HMAC-SHA256署名付きメッセージイベント配信・永続リトライ・SSRF対策・連合経由の管理）、イベントソーシングによるカスタム絵文字・スタンプ（インライン `:name:` 表示、スタンプピッカー、コミュニティ設定での管理、連合画像プロキシ）**、**サーバー管理のボットアカウント（管理者が作成するボットユーザー、長期有効なBearerトークン、メッセージ・メンバー一覧・プロフィールでのBOTバッジ、ログイン拒否、削除時のトークン失効）とスラッシュコマンド登録（`/bots/@me/commands`）・入力欄での `/` オートコンプリート**、**ホスト署名付きコミュニティチェックポイントと参加サーバー間ゴシップによるホスト分裂（equivocation）検知・証拠保存・管理画面の検証ボタン**、**プレゼンスとカスタムステータス（オンライン／退席中／取り込み中／オフライン表示、ステータス絵文字・テキスト、ゲートウェイのリアルタイムpresence配信、メンバー一覧のドット表示とプロフィール表示）**、**チャンネルスローモード（最大6時間の `slowmode_seconds`・`429 rate_limited`・オーナー/`manage_messages` バイパス）、予約メッセージ（永続キュー＋バックグラウンド送信ワーカー・一覧/取消UI・日時指定モーダル）、メッセージ編集履歴（履歴APIと初回/各編集を表示するモーダル）**、**OAuth 2.0 外部アプリ接続（Authorization Code + PKCE S256、public/confidential クライアント、スコープ付きアクセス/リフレッシュトークンのローテーションと再利用検知、同意画面、開発者アプリと接続済みアプリの管理・失効を行う Apps & integrations 画面、ゲートウェイ/E2EE のスコープ強制）**、**PWA 対応（スタンドアロン manifest・アイコン・Service Worker によるアプリシェル先読み・オフライン時のナビゲーションフォールバック・コミュニティ/メンバー/直近チャンネルイベントのローカルキャッシュとオフライン閲覧フォールバック）**を含む React Web クライアント MVP。

## ロードマップ

[docs/roadmap.md](docs/roadmap.md) を参照。要約: 仕様 v0.2 → 単一サーバー MVP（Go サーバー + TS Web クライアント）→ 3サーバー連合デモ → E2EE DM（MLS）→ Voice & Video → 分散型コミュニティ。

## コントリビューション

現在は仕様策定の初期段階です。プロトコルへのフィードバックを特に歓迎します。大きな変更は事前に issue / discussion で相談してください。

## ライセンス

[GNU Affero General Public License v3.0](LICENSE) © Studio NØSa
