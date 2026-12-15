<div align="center" dir="rtl">

# cert-manager-webhook-parspack

**صدور خودکار گواهی SSL رایگان (Let's Encrypt) برای دامنه‌هایی که DNS آن‌ها روی پارس‌پک است، از طریق cert-manager**

[![CI](https://github.com/hamedsabzian/cert-manager-webhook-parspack/actions/workflows/ci.yml/badge.svg)](https://github.com/hamedsabzian/cert-manager-webhook-parspack/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

[English](README.md) | فارسی

</div>

<div dir="rtl">

> **پروژه‌ی غیررسمی.** این پروژه ارتباطی با پارس‌پک ندارد و توسط آن‌ها تأیید یا پشتیبانی نمی‌شود. فقط از API عمومی CDN/DNS پارس‌پک استفاده می‌کند.

## این پروژه چیست؟

[cert-manager](https://cert-manager.io) می‌تواند گواهی TLS را به‌صورت خودکار از Let's Encrypt بگیرد. برای اثبات مالکیت دامنه با روش **DNS-01**، باید یک رکورد موقت TXT با نام `_acme-challenge` در DNS دامنه ساخته شود. cert-manager به‌صورت پیش‌فرض پارس‌پک را پشتیبانی نمی‌کند و برای این کار به یک «وب‌هوک» نیاز دارد.

این پروژه همان وب‌هوک است. داخل کلاستر Kubernetes اجرا می‌شود و وقتی cert-manager درخواست کند:

1. رکورد TXT چالش را در زون پارس‌پک **می‌سازد**،
2. **صبر می‌کند تا همه‌ی نیم‌سرورهای (nameserver) معتبر آن را نشان بدهند** تا اعتبارسنجی Let's Encrypt قابل‌اعتماد باشد،
3. بعد از پایان چالش، رکورد را **پاک می‌کند**.

## به چه دردی می‌خورد؟

- گرفتن **گواهی وایلدکارد** (`*.example.com`) برای دامنه‌های پارس‌پک؛ کاری که روش HTTP-01 نمی‌تواند انجام دهد.
- گرفتن گواهی برای سرویس‌هایی که **از اینترنت در دسترس نیستند**.
- صدور و **تمدید کاملاً خودکار**، بدون ویرایش دستی DNS.

## امکانات

- پیاده‌سازی رابط وب‌هوک خارجی cert-manager (`Present` / `CleanUp`).
- **کنترل انتشار (propagation):** `Present` فقط وقتی موفق می‌شود که *همه* نیم‌سرورهای معتبر (به‌صورت هم‌زمان پرسیده می‌شوند) مقدار TXT را برگردانند. نیم‌سرورهای پارس‌پک ممکن است چند دقیقه تأخیر داشته باشند و اگر چالش در حالتی تأیید شود که یکی از آن‌ها هنوز قدیمی است، اعتبارسنجی چندنقطه‌ای Let's Encrypt رد می‌شود.
- **رکورد یتیم باقی نمی‌ماند:** هر درخواست حداکثر ۲۰ ثانیه (و هر تماس API حداکثر ۸ ثانیه) وقت دارد تا سرور افزونه (extension apiserver) آن را وسط کار قطع نکند. حذف رکورد در `CleanUp` تا ۴ بار با تأخیر نمایی تکرار می‌شود، آن هم فقط برای خطاهایی که تکرار می‌تواند آن‌ها را حل کند (خطای شبکه، 5xx، 429، 408).
- **تکرارپذیر (idempotent):** اجرای دوباره‌ی `Present` مقدارهای TXT تکراری نمی‌سازد و اجرای دوباره‌ی `CleanUp` موفق حساب می‌شود.
- **امن برای وایلدکارد:** رکوردها همیشه با محتوای دقیق TXT شناسایی می‌شوند. `example.com` و `*.example.com` دو چالش هم‌زمان روی یک هاست می‌سازند؛ حذف یکی هرگز دیگری را پاک نمی‌کند.
- **کش شناسه‌ی زون (UUID)** به مدت ۱ ساعت؛ با پاسخ `404` پارس‌پک خودکار باطل می‌شود.
- ایمیج کوچک و بدون دسترسی root، با اجرای تست‌های واحد هنگام build.

## چطور کار می‌کند؟

```
Ingress / Certificate ──► cert-manager ──► ClusterIssuer (solver با نام "parspack")
                                                   │
                                                   ▼
                                       cert-manager-webhook-parspack
                                       │            │             │
                       پیدا کردن UUID  │  ساخت      │  بررسی روی  │  حذف TXT
                       زون (API پارس‌پک)│  رکورد TXT │  همه NSها   │  (CleanUp)
                                       ▼            ▼             ▼
                                 API پارس‌پک    API پارس‌پک    DNS معتبر
```

جزئیات کامل جریان کار و دلیل تصمیم‌های طراحی در [docs/how-it-works.fa.md](docs/how-it-works.fa.md) آمده است.

## پیش‌نیازها

- Kubernetes همراه با [cert-manager](https://cert-manager.io) نسخه‌ی **۱.۱۵ یا بالاتر** (با نسخه‌ی ۱.۱۵.۳ build شده است).
- دامنه‌ای که نیم‌سرورهایش مال پارس‌پک باشد (`*.parspack.net`).
- توکن API پنل CDN پارس‌پک (داشبورد CDN پارس‌پک ← *Generate API token*).

> **توکن API را مثل یک رمز عبور حساس نگه دارید.** طبق داشبورد پارس‌پک، این توکن به کلیدهای خصوصی ذخیره‌شده دسترسی خواندن دارد. آن را در یک `Secret` کوبرنتیز نگه دارید و هرگز مستقیم داخل `ClusterIssuer` ننویسید.

## نصب

### ۱. ساخت ایمیج

```bash
docker build -t <your-registry>/cert-manager-webhook-parspack:0.1.0 .
docker push <your-registry>/cert-manager-webhook-parspack:0.1.0
```

در هنگام build دستور `go test ./...` اجرا می‌شود و با شکست هر تست، build متوقف می‌شود.

### ۲. استقرار وب‌هوک

این مخزن فعلاً فقط کد وب‌هوک و ایمیج را دارد. **Helm chart یا manifest آماده‌ی کوبرنتیز در آن نیست.** ایمیج را مثل وب‌هوک نمونه‌ی خود cert-manager مستقر کنید؛ [cert-manager/webhook-example](https://github.com/cert-manager/webhook-example/tree/master/deploy/example-webhook) را ببینید و با نیاز خود تطبیق دهید. به‌طور خلاصه لازم دارید:

- یک `Deployment` و `Service` که ایمیج را اجرا کند و متغیر محیطی **`GROUP_NAME`** را داشته باشد (اجباری است؛ بدون آن برنامه با panic متوقف می‌شود). مقدارش یک API group متعلق به شما باشد، مثلاً `acme.example.com`؛
- ثبت `APIService` و گواهی سرویس‌دهی وب‌هوک، مثل chart مرجع؛
- RBAC که به service account وب‌هوک اجازه‌ی **`get` روی Secretها در نیم‌اسپیسی که توکن در آن است** (معمولاً `cert-manager`) بدهد، به‌علاوه‌ی RBAC استاندارد وب‌هوک از chart مرجع.

اگر Helm chart بنویسید و بفرستید خیلی خوشحال می‌شویم؛ [CONTRIBUTING.fa.md](CONTRIBUTING.fa.md) را ببینید.

### ۳. ساخت Secret توکن

```bash
kubectl -n cert-manager create secret generic parspack-api-token \
  --from-literal=apiToken='<YOUR_PARSPACK_API_TOKEN>'
```

### ۴. ساخت ClusterIssuer

```yaml
apiVersion: cert-manager.io/v1
kind: ClusterIssuer
metadata:
  name: parspack-issuer
spec:
  acme:
    server: https://acme-v02.api.letsencrypt.org/directory
    email: you@example.com
    privateKeySecretRef:
      name: parspack-issuer-account-key
    solvers:
      - dns01:
          webhook:
            groupName: acme.example.com   # باید با GROUP_NAME برابر باشد
            solverName: parspack
            config:
              apiTokenSecretRef:
                name: parspack-api-token
                key: apiToken
              ttl: 60
```

مثال‌های بیشتر در پوشه‌ی [`examples/`](examples) است. هنگام آزمایش از سرور **staging** در Let's Encrypt (`https://acme-staging-v02.api.letsencrypt.org/directory`) استفاده کنید تا به محدودیت تعداد درخواست نخورید.

### ۵. درخواست گواهی

```yaml
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: my-app
  annotations:
    cert-manager.io/cluster-issuer: "parspack-issuer"
spec:
  tls:
    - hosts: ["app.example.com"]
      secretName: my-app-tls
  # ...
```

## تنظیم لازم در cert-manager

cert-manager به‌صورت پیش‌فرض انتشار DNS-01 را از طریق DNS خود کلاستر بررسی می‌کند و ممکن است پاسخ منفی (`NXDOMAIN`) را کش کند و بررسی گیر کند. آن را به resolverهای عمومی وصل کنید:

```
--dns01-recursive-nameservers=1.1.1.1:53,8.8.8.8:53
--dns01-recursive-nameservers-only
```

## تنظیمات

در `solvers[].dns01.webhook.config` تنظیم می‌شوند:

| فیلد | پیش‌فرض | توضیح |
|---|---|---|
| `apiTokenSecretRef.name` | — (**اجباری**) | نام Secretی که توکن را دارد. باید در نیم‌اسپیسی باشد که cert-manager برای issuer در نظر می‌گیرد (برای `ClusterIssuer` یعنی `cert-manager`). |
| `apiTokenSecretRef.key` | `apiToken` | کلید داخل Secret. |
| `ttl` | `60` | TTL رکورد TXT. باید یکی از مقادیر مجاز پارس‌پک باشد (۱، ۲، ۵، ۱۰، ۳۰، ۶۰، ۱۸۰، ۳۰۰ و …). |
| `apiBase` | `https://my.parspack.com/cdnapi` | آدرس پایه‌ی API پارس‌پک. |

متغیر محیطی:

| متغیر | اجباری | توضیح |
|---|---|---|
| `GROUP_NAME` | بله | نام API group که وب‌هوک ارائه می‌دهد؛ باید با `groupName` در issuer یکی باشد. |

## فراخوانی‌های API پارس‌پک

| هدف | Endpoint |
|---|---|
| پیدا کردن UUID زون | `GET /external/api/v1/zones` |
| خواندن رکوردها | `GET /external/api/v2/zones/{uuid}/dns-records` |
| ساخت TXT | `POST /external/api/v2/zones/{uuid}/dns-records` |
| حذف TXT | `DELETE /external/api/v2/zones/{uuid}/dns-records` |

## محدودیت‌های شناخته‌شده

- **جست‌وجوی زون فقط یک صفحه (۲۰۰ زون) را می‌خواند.** حساب‌هایی با بیش از ۲۰۰ زون فعلاً پشتیبانی نمی‌شوند.
- **راه‌حل موقت User-Agent.** مشاهده شده WAF پارس‌پک به User-Agent پیش‌فرض Go (`Go-http-client`) با خطای `403 IP Blocked` جواب می‌دهد؛ برای همین وب‌هوک `curl/8.0` می‌فرستد. اگر پارس‌پک این رفتار را عوض کرد، ثابت `userAgent` در `main.go` را تغییر دهید.
- Helm chart یا manifest همراه پروژه نیست (بخش [نصب](#۲-استقرار-وب‌هوک) را ببینید).
- این پروژه بر اساس رفتار واقعی API پارس‌پک نوشته شده (مثلاً پاسخ `400 Records not found…` برای حذف رکورد ناموجود)، نه یک قرارداد رسمی؛ ممکن است با تغییر API از کار بیفتد.

## توسعه

```bash
go vet ./...
go test ./...      # تست واحد؛ به شبکه یا کلاستر نیاز ندارد
docker build .     # تست‌ها را هم اجرا می‌کند
```

تست‌ها تبدیل FQDN به هاست، مقادیر پیش‌فرض تنظیمات، کش UUID زون و باطل شدن آن با 404، سیاست تکرار `CleanUp`، سقف زمان هر درخواست و کنترل انتشار را پوشش می‌دهند.

## مشارکت

issue و pull request خوشحالمان می‌کند. اول [CONTRIBUTING.fa.md](CONTRIBUTING.fa.md) و [آیین‌نامه رفتاری](CODE_OF_CONDUCT.md) را بخوانید. مشکلات امنیتی را طبق [SECURITY.fa.md](SECURITY.fa.md) به‌صورت خصوصی گزارش کنید.

## مجوز

[MIT](LICENSE)

</div>
