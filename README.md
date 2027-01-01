<div dir="rtl" align="center">

# وب‌هوک پارس‌پک برای cert-manager

**صدور و تمدید خودکار گواهی TLS از Let's Encrypt برای دامنه‌هایی که DNS آن‌ها روی پارس‌پک است**

**فارسی** · [English](README.en.md)

[![CI](https://github.com/hamedsabzian/cert-manager-webhook-parspack/actions/workflows/ci.yml/badge.svg)](https://github.com/hamedsabzian/cert-manager-webhook-parspack/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

</div>

<div dir="rtl">

اگر DNS دامنه‌تان را در پارس‌پک مدیریت می‌کنید، با این وب‌هوک می‌توانید در کوبرنتیز برای دامنهٔ اصلی (`example.com`) و زیردامنه‌هایش (`*.example.com`) یک گواهی وایلدکارد بگیرید. برای صدور یا تمدید گواهی لازم نیست رکورد DNS را دستی تغییر دهید یا سرویس را در دسترس اینترنت بگذارید.

در روش **DNS-01**، وب‌هوک به درخواست [cert-manager](https://cert-manager.io) یک رکورد موقت `TXT` با نام `_acme-challenge` در پارس‌پک می‌سازد. وقتی همهٔ نیم‌سرورهای دامنه مقدار درست را برگردانند، اعتبارسنجی ادامه پیدا می‌کند. در پایان، وب‌هوک فقط مقدار مربوط به همان چالش را پاک می‌کند. [جزئیات فنی](docs/how-it-works.md)

> این پروژه **غیررسمی** است و از API عمومی سرویس CDN پارس‌پک استفاده می‌کند. پارس‌پک در توسعه، تأیید یا پشتیبانی آن نقشی ندارد.

## پیش از شروع

- یک کلاستر کوبرنتیز با [cert-manager](https://cert-manager.io/docs/installation/) نسخهٔ ۱.۱۵ یا بالاتر داشته باشید. پروژه با نسخهٔ `1.15.3` ساخته شده است.
- مطمئن شوید نیم‌سرورهای دامنه به پارس‌پک (`*.parspack.net`) اشاره می‌کنند و رکوردهای عمومی دامنه از اینترنت قابل بررسی‌اند.
- از بخش **Generate API token** در پنل CDN پارس‌پک توکن بگیرید.
- برای اجرای دستورهای زیر به Git، Docker، یک رجیستری در دسترس کلاستر، Bash و `kubectl` نیاز دارید.

**این مخزن هنوز چارت Helm یا فایل‌های آمادهٔ استقرار وب‌هوک را ندارد.** پوشهٔ [نمونه‌ها](examples/) برای تنظیم توکن، صادرکننده و گواهی است. برای استقرار خود وب‌هوک، مرحلهٔ ۲ را ببینید.

## نصب و دریافت اولین گواهی

### ۱. ایمیج را بسازید

در دستورهای زیر `registry.example.com/team` را با آدرس رجیستری و مسیر پروژهٔ خودتان جایگزین کنید.

<div dir="ltr">

```bash
git clone https://github.com/hamedsabzian/cert-manager-webhook-parspack.git
cd cert-manager-webhook-parspack
IMAGE=registry.example.com/team/cert-manager-webhook-parspack:0.1.0
docker build -t "$IMAGE" . && docker push "$IMAGE"
```

</div>

در زمان ساخت ایمیج، `go test ./...` اجرا می‌شود. اگر آزمونی شکست بخورد، ساخت ایمیج متوقف می‌شود.

### ۲. وب‌هوک را در کلاستر مستقر کنید

[چارت نمونهٔ cert-manager](https://github.com/cert-manager/webhook-example/tree/master/deploy/example-webhook) را برای کلاستر خود تنظیم کنید.

- در `Deployment` آدرس ایمیج مرحلهٔ قبل را قرار دهید و یک `Service` برای آن بسازید.
- متغیر محیطی `GROUP_NAME` را روی نام یک گروه API زیر دامنهٔ خودتان تنظیم کنید، مثلاً `acme.example.com`. وب‌هوک بدون این متغیر اجرا نمی‌شود.
- مانند چارت نمونه، گواهی TLS سرویس، ثبت `APIService` و مجوزهای RBAC وب‌هوک را تنظیم کنید. نام گروه در `APIService` باید با `GROUP_NAME` یکی باشد.
- به حساب سرویس وب‌هوک مجوز `get` روی Secret توکن پارس‌پک در فضای نام مرحلهٔ بعد بدهید.

### ۳. توکن پارس‌پک را در یک Secret ذخیره کنید

طبق هشدار پنل پارس‌پک، این توکن می‌تواند کلیدهای خصوصی ذخیره‌شده را بخواند. **توکن را در مخزن، فایل تنظیمات یا گزارش خطا قرار ندهید.** دستور زیر توکن را در Bash بدون نمایش روی صفحه می‌خواند.

<div dir="ltr">

```bash
read -rs -p 'ParsPack API token: ' PARSPACK_TOKEN && printf '\n'
printf '%s' "$PARSPACK_TOKEN" | kubectl -n cert-manager create secret generic parspack-api-token \
  --from-file=apiToken=/dev/stdin
unset PARSPACK_TOKEN
```

</div>

برای `ClusterIssuer`، فضای نام پیش‌فرض توکن `cert-manager` است. اگر [فضای نام منابع کلاستر](https://cert-manager.io/docs/configuration/#cluster-resource-namespace) را با `--cluster-resource-namespace` تغییر داده‌اید، همان مقدار را در دستور بالا و مجوزهای وب‌هوک به کار ببرید. [نمونهٔ ساختار Secret](examples/secret.yaml)

### ۴. صادرکننده را تنظیم کنید

فایل [clusterissuer.yaml](examples/clusterissuer.yaml) دو صادرکننده دارد. در **هر دو بخش**، `you@example.com` را با ایمیل خودتان و `acme.example.com` را با مقدار دقیق `GROUP_NAME` جایگزین کنید. مقدار `solverName` باید `parspack` بماند.

<div dir="ltr">

```bash
kubectl apply -f examples/clusterissuer.yaml
kubectl get clusterissuer parspack-issuer-staging parspack-issuer
```

</div>

وقتی مقدار `READY` برای `parspack-issuer-staging` برابر `True` شد، گواهی آزمایشی درخواست کنید.

### ۵. اول صدور گواهی را آزمایش کنید

فایل [certificate-wildcard.yaml](examples/certificate-wildcard.yaml) به‌صورت پیش‌فرض از صادرکنندهٔ **اصلی** استفاده می‌کند. برای آزمایش، یک کپی از آن بسازید.

<div dir="ltr">

```bash
cp examples/certificate-wildcard.yaml certificate-staging.yaml
```

</div>

در `certificate-staging.yaml` این مقادیر را تغییر دهید تا گواهی آزمایشی جدا از گواهی اصلی ذخیره شود.

| فیلد | مقدار آزمایشی |
|---|---|
| `metadata.name` | `example-com-staging` |
| `spec.secretName` | `example-com-staging-tls` |
| `spec.issuerRef.name` | `parspack-issuer-staging` |
| `spec.dnsNames` | به‌جای `example.com` و `"*.example.com"` دامنهٔ خودتان و وایلدکارد آن را بنویسید. گیومه‌ها را نگه دارید. |

<div dir="ltr">

```bash
kubectl apply -f certificate-staging.yaml
kubectl -n default get certificate example-com-staging -w
```

</div>

وقتی `READY` برابر `True` شد، با `Ctrl+C` از حالت مشاهده خارج شوید. گواهی آزمایشی برای بررسی فرایند صدور است و مرورگرها به آن اعتماد نمی‌کنند.

### ۶. گواهی اصلی را بگیرید

در فایل اصلی [certificate-wildcard.yaml](examples/certificate-wildcard.yaml) همان دامنه‌ها را در `spec.dnsNames` قرار دهید و `spec.issuerRef.name` را برابر `parspack-issuer` نگه دارید. پس از آماده شدن صادرکنندهٔ اصلی، دستورهای زیر را اجرا کنید.

<div dir="ltr">

```bash
kubectl apply -f examples/certificate-wildcard.yaml
kubectl -n default get certificate example-com -w
```

</div>

با آماده شدن گواهی، cert-manager آن را در Secret به نام `example-com-tls` در فضای نام `default` ذخیره و به‌موقع تمدید می‌کند. برای استفاده در `Ingress`، همین نام را در `spec.tls[].secretName` بنویسید. گواهی و Ingress باید در یک فضای نام باشند.

## اگر گواهی آماده نشد

<div dir="ltr">

```bash
kubectl -n default describe certificate example-com-staging
kubectl -n default get challenges
kubectl -n default describe challenge
```

</div>

- **وب‌هوک در دسترس نیست.** وضعیت `APIService`، گواهی سرویس و یکسان بودن `groupName` و `GROUP_NAME` را بررسی کنید.
- **خواندن توکن خطا می‌دهد.** نام Secret، کلید `apiToken`، فضای نام و مجوز `get` حساب سرویس را بررسی کنید.
- **پیام `TXT … not yet served` را می‌بینید.** هماهنگ شدن نیم‌سرورها گاهی چند دقیقه طول می‌کشد. cert-manager دوباره تلاش می‌کند. اگر خطا ادامه داشت، دسترسی وب‌هوک به تک‌تک نیم‌سرورهای دامنه را بررسی کنید.

اگر پاسخ DNS داخل کلاستر با پاسخ عمومی فرق دارد، می‌توانید [تنظیمات بررسی DNS-01](https://cert-manager.io/docs/configuration/acme/dns01/#setting-nameservers-for-dns01-self-check) را در کنترلر cert-manager تغییر دهید. برای نمونه، اگر کلاستر به سرورهای زیر دسترسی دارد، می‌توانید این دو گزینه را به آرگومان‌های کنترلر اضافه کنید.

<div dir="ltr">

```text
--dns01-recursive-nameservers=1.1.1.1:53,8.8.8.8:53
--dns01-recursive-nameservers-only
```

</div>

این تنظیم اختیاری است. کش این سرورها ممکن است بررسی را طولانی‌تر کند. وب‌هوک همچنان مستقیماً از همهٔ نیم‌سرورهای دامنه پرس‌وجو می‌کند.

## تنظیمات وب‌هوک

فیلدهای زیر را در `spec.acme.solvers[].dns01.webhook.config` تنظیم کنید.

| فیلد | پیش‌فرض | کاربرد |
|---|---|---|
| `apiTokenSecretRef.name` | الزامی | نام Secret حاوی توکن پارس‌پک |
| `apiTokenSecretRef.key` | `apiToken` | نام کلید توکن در Secret |
| `ttl` | `60` | مدت اعتبار رکورد TXT برحسب ثانیه، از مقادیر مجاز پارس‌پک |
| `apiBase` | `https://my.parspack.com/cdnapi` | نشانی پایهٔ API پارس‌پک |

## فراخوانی‌های API پارس‌پک

| هدف | Endpoint |
|---|---|
| پیدا کردن UUID زون | `GET /external/api/v1/zones` |
| خواندن رکوردها | `GET /external/api/v2/zones/{uuid}/dns-records` |
| ساخت TXT | `POST /external/api/v2/zones/{uuid}/dns-records` |
| حذف TXT | `DELETE /external/api/v2/zones/{uuid}/dns-records` |

## محدودیت‌ها

- وب‌هوک فقط ۲۰۰ ناحیهٔ DNS اول حساب را بررسی می‌کند. اگر دامنه در صفحهٔ بعد باشد، وب‌هوک آن را پیدا نمی‌کند.
- پیاده‌سازی بر اساس رفتار مشاهده‌شدهٔ API پارس‌پک است و ممکن است با تغییر آن نیاز به به‌روزرسانی داشته باشد. [توضیح رفتار API و محدودیت‌های زمانی](docs/how-it-works.md)

## مشارکت و پشتیبانی

برای [گزارش اشکال یا پیشنهاد قابلیت](https://github.com/hamedsabzian/cert-manager-webhook-parspack/issues/new/choose) می‌توانید فارسی بنویسید. برای اجرای آزمون‌ها و ارسال تغییرات، [راهنمای مشارکت](CONTRIBUTING.md) و [آیین‌نامهٔ رفتاری](CODE_OF_CONDUCT.md) را بخوانید.

مشکلات امنیتی را طبق [سیاست امنیتی](SECURITY.md) به‌صورت خصوصی گزارش کنید.

## مجوز

[MIT](LICENSE)

</div>
