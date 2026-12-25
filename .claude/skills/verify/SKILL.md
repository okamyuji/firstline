---
name: verify
description: firstlineのバイナリをビルドしてHTTPSで起動し、E2Eと手での操作で確かめる。販売、決済、管理画面、サブコマンドの動きを変えたら、出す前に使う。文書やテストだけの変更では使わない。
---

リポジトリの直下で、次の順に実行する。シェルの変数は呼び出しをまたぐと消えるので、続けて使うコマンドは1回にまとめるか、値を控えて設定し直す。

1. 実際のバイナリを動かすE2Eを流す。普段の設定でDBの接続先などが環境変数にあると引き継がれるので、先に消す。

   ```sh
   unset $(env | sed -n 's/^\(FIRSTLINE_[A-Z_]*\)=.*/\1/p')
   bash scripts/e2e.sh
   ```

2. 使い捨てのデータでサーバーを起動する。普段使う`tmp/`のDBには触らない。

   ```sh
   unset $(env | sed -n 's/^\(FIRSTLINE_[A-Z_]*\)=.*/\1/p')
   d=$(mktemp -d /tmp/fl.XXXXXX); mkdir "$d/run"; go build -o "$d/firstline" ./cmd/firstline
   openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=localhost -keyout "$d/key.pem" -out "$d/cert.pem" 2>/dev/null
   export FIRSTLINE_DB_PATH=$d/f.db FIRSTLINE_LOCK_PATH=$d/f.lock FIRSTLINE_ADMIN_SOCK=$d/run/a.sock FIRSTLINE_TLS_CERT=$d/cert.pem FIRSTLINE_TLS_KEY=$d/key.pem
   export FIRSTLINE_ADDR=:8443 FIRSTLINE_BASE_URL=https://localhost:8443 FIRSTLINE_TOKEN_KEY=$(head -c 48 /dev/urandom | base64) FIRSTLINE_METRICS=none
   "$d/firstline" serve > "$d/log" 2>&1 & pid=$!
   curl -sk --retry 20 --retry-connrefused --retry-delay 1 -o /dev/null -w '%{http_code}\n' https://localhost:8443/
   curl -s -w ' %{http_code}\n' http://127.0.0.1:9090/healthz
   kill -0 "$pid" || tail -2 "$d/log"
   openssl rand -hex 16 > "$d/pw"; "$d/firstline" create-organizer -email organizer@example.com < "$d/pw"
   ```

   管理画面には`organizer@example.com`と`$d/pw`のパスワードでログインする。

   `kill -0`の行がログを出したら、ポートを別のサーバーが使っている。その応答を結果と取り違えないように、先に原因をなくす。

3. 変えた画面かサブコマンドを操作し、壊しにいく。同じ操作を2回、存在しないURL、空や長すぎる入力、同じメールアドレスでの主催者の追加、`serve`を動かしたままの2つ目の`serve`から、変更に関わるものを選ぶ。

   ```sh
   "$d/firstline" create-organizer -email organizer@example.com < "$d/pw"; echo "exit $?"
   curl -sk -o /dev/null -w '%{http_code}\n' https://localhost:8443/no-such-page
   ```

4. 止めて、使い捨ての場所を消す。

   ```sh
   kill "$pid"; while kill -0 "$pid" 2>/dev/null; do sleep 0.2; done; tail -2 "$d/log"; rm -r "$d"
   ```

5. 実行したコマンドと出力を報告する。起動やビルドの失敗は、そのまま書く。
