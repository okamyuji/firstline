# 照会トークンのCookie化と失敗の回数の永続化の実装計画

設計は[ADR-0007](../design/adr/ADR-0007-lookup-cookie-and-persistent-limits.md)です。2つのPRに分け、どちらも失敗するテストを先に書きます。

## PR 1 照会トークンをCookieへ移す

| 順 | 変更 | 確かめるテスト |
|---|---|---|
| 1 | `internal/web/public.go`の購入の応答で`__Secure-firstline_purchase`を渡し、クエリのないURLへ移す | Cookieの属性と期限、`Location`にトークンがないこと |
| 2 | 購入状況はCookieだけを読む。無効なら`/lookup`へ移し、htmxの要求には`HX-Redirect`で知らせる | クエリのトークンを無視すること、別の購入のCookieと照会のリンクのトークンを拒むこと、期限の前後 |
| 3 | `GET /lookup?token=`でトークンを埋める。照会に成功したらCookieを渡す | 失敗した後も入力欄にトークンが残ること、不正なUTF-8を埋めないこと |
| 4 | 照会の失敗を`auth.Throttle`で数える。無効なトークンはIPアドレスだけで数える | 5回と20回の境目、15分後の解除、Cookieを持つ画面が止まらないこと |
| 5 | `internal/app/mailer.go`のリンクを`/lookup?token=`に変える | メールの本文のURL |
| 6 | E2Eを直し、購入したのとは別のブラウザがメールのリンクから照会する流れを足す | `scripts/e2e.sh` |

## PR 2 失敗の回数をDBに残し、IPv6を/64で数える

| 順 | 変更 | 確かめるテスト |
|---|---|---|
| 1 | 3つの方言に表`auth_failures`と、追加、読み込み、削除のSQLを足す | `internal/store/storetest` |
| 2 | `auth.Throttle`に、時刻の順に失敗を数え直す読み込みを足す | 上限に届いてから解除までの間の再起動 |
| 3 | 失敗を非同期項目で書き、待ち受けを開く前に読み込み、30分より古い行を消す | 再起動をまたぐログインと照会の拒否 |
| 4 | IPv6を先頭の64ビットで数える | 同じ/64、隣の/64、IPv4をIPv6の形で表したアドレス |

どちらのPRも`bash scripts/check.sh`を通してから出します。
