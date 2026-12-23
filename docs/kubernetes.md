# Kubernetes で動かす

`deploy/k8s` に最小のマニフェストがあります。

## 先に知っておくこと

- **Pod は 1 つだけ**です。データベースが SQLite なので、`replicas` を増やせません。更新のときは数秒止まります。
- **NFS や SMB のボリュームは使わないでください。** SQLite のデータベースが壊れることがあります。
- アクセスを複数の Pod に分散したい用途には向きません。

## 入れる

```bash
git clone https://github.com/albardoo02/klados && cd klados
# deploy/k8s/deployment.yaml の -title などを書き換えてから
kubectl create namespace klados
kubectl apply -n klados -k deploy/k8s
kubectl rollout status -n klados deploy/klados

# 最初の管理者を作る（パスワードを 2 回聞かれます）
kubectl exec -n klados -it deploy/klados -- /klados user add -role admin -data /data 名前

# 手元で確認する（http://localhost:8080）
kubectl port-forward -n klados svc/klados 8080:80
```

イメージは自分でも作れます。

```bash
docker build -t registry.example.com/klados:1 . && docker push registry.example.com/klados:1
(cd deploy/k8s && kustomize edit set image ghcr.io/albardoo02/klados=registry.example.com/klados:1)
```

## 再起動したら最新版にする

`deployment.yaml` と `backup.yaml` のコンテナに `imagePullPolicy: Always` を足し、イメージのタグを `latest` にします。
`latest` はリリース（`v` で始まるタグ）のときだけ更新されます。レジストリに接続できない間は、Pod が起動できなくなります。

## 公開する

`deployment.yaml` の `-secure-cookie`、`-base-url`、`-trusted-proxies` の行のコメントを外します。
`-trusted-proxies` を指定しないと、全員が Ingress の IP からのアクセスに見えるため、
誰かがログインに何度か失敗しただけで、全員がしばらくログインできなくなります。

```yaml
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: klados
  annotations:
    nginx.ingress.kubernetes.io/proxy-body-size: 25m # ingress-nginx の既定は 1 MB で、画像を送れない
spec:
  ingressClassName: nginx
  rules:
    - host: wiki.example.com
      http:
        paths:
          - path: /
            pathType: Prefix
            backend:
              service:
                name: klados
                port: {name: http}
  tls:
    - hosts: [wiki.example.com]
      secretName: klados-tls
```

## サイトを増やす

本体のサイトに管理者でログインし、「ほかのサイト」から作ります。Pod も PVC も増やす必要はありません。
作ったら、そのホスト名も同じ Service（`klados`）に向けます。Ingress なら `rules` にホスト名を足し、
Cloudflare Tunnel なら同じ行き先でホスト名を足します。リバースプロキシは、元の `Host` ヘッダーをそのまま渡してください。

## 毎日バックアップする

`deploy/k8s/backup.yaml` を `kustomization.yaml` の `resources` に加えると、動かしたまま毎日バックアップします。
保存先のボリュームは NFS でも構いません。すぐに 1 回取るには次のようにします。

```shell
kubectl create job -n klados --from=cronjob/klados-backup backup-now
```

## 既存のデータを移す・取り出す

イメージにはシェルも `tar` も無いので、Klados を止めてから、同じボリュームを付けた一時的な Pod を使います。
動いている間に `klados.db` だけをコピーすると、壊れたコピーになることがあります。

```bash
kubectl scale -n klados deploy/klados --replicas=0
kubectl wait -n klados --for=delete pod -l app.kubernetes.io/name=klados --timeout=60s
kubectl run -n klados copy --image=busybox --restart=Never --overrides='{"spec":{
  "securityContext":{"runAsUser":65532,"runAsGroup":65532,"fsGroup":65532},
  "containers":[{"name":"copy","image":"busybox","command":["sleep","3600"],"volumeMounts":[{"name":"data","mountPath":"/data"}]}],
  "volumes":[{"name":"data","persistentVolumeClaim":{"claimName":"klados-data"}}]}}'
kubectl wait -n klados --for=condition=Ready pod/copy

kubectl cp -n klados --no-preserve ./data/. copy:/data     # 手元の data を入れる（中身は上書きされます）
kubectl cp -n klados copy:/data ./backup                   # 取り出してバックアップする

kubectl delete -n klados pod copy
kubectl scale -n klados deploy/klados --replicas=1
```
