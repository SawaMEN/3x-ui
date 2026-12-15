# 3X-UI

<p align="center">
  <img src="./media/3x-ui-cyberpunk.svg" alt="3X-UI" width="460">
</p>

Панель управления VPN-подключениями, клиентами, подписками, маршрутизацией и статистикой.

## Установка на Linux

Поддерживаются **amd64** и **arm64** (Ubuntu, Debian и другие Linux с systemd; Alpine с OpenRC). Для установки нужны права **root**, `bash`, `curl` и доступ к GitHub.

### 1. Автоматический выбор версии

```bash
bash <(curl -fsSL https://raw.githubusercontent.com/SawaMEN/3x-ui/main/install.sh)
```

Установщик выбирает последний совместимый стабильный релиз, но **может автоматически перейти на DEV**, если Stable пока не поддерживает новую миграцию ядра.

### 2. Версия для разработки (DEV)

Установка последней опубликованной предварительной сборки `dev-latest`:

```bash
bash <(curl -fsSL https://raw.githubusercontent.com/SawaMEN/3x-ui/main/install.sh) dev-latest
```

### 3. Определённая стабильная версия (Stable)

Укажите тег нужного релиза из [GitHub Releases](https://github.com/SawaMEN/3x-ui/releases). Например, `v3.9.8`:

```bash
bash <(curl -fsSL https://raw.githubusercontent.com/SawaMEN/3x-ui/main/install.sh) v3.9.8
```

Старые стабильные версии могут быть несовместимы с новым ядром.

## Обновление

```bash
x-ui update                         # последний совместимый релиз (возможно DEV)
x-ui update-dev                     # последняя DEV-сборка
XUI_UPDATE_TAG=v3.9.8 x-ui update   # конкретный Stable-релиз
```

Перед переключением версий сделайте резервную копию. Откат на несовместимую старую версию с новым ядром блокируется.

## Управление

```bash
x-ui             # меню управления
x-ui start       # запуск
x-ui stop        # остановка
x-ui restart     # перезапуск
x-ui status      # состояние
x-ui settings    # настройки
x-ui enable      # автозапуск включить
x-ui disable     # автозапуск отключить
x-ui log         # журналы
x-ui update      # обновление
x-ui update-dev  # обновление DEV
x-ui uninstall   # удаление
```

## Вход через VK ID для VK TURN

Для автоматического создания звонка зарегистрируйте веб-приложение VK ID с доступом к методу VK API `calls.start`. В кабинете VK ID добавьте HTTPS-адрес возврата на том же домене, где открывается панель. Если у панели задан префикс, включите его в адрес.

Добавьте в файл окружения службы x-ui, например `/etc/default/x-ui`, и перезапустите панель.

```dotenv
XUI_VKID_APP_ID=12345678
XUI_VKID_REDIRECT_URI=https://panel.example.com/panel/api/server/vk-turn-proxy/vk-auth/callback
```

Если для вашего приложения VK выдал дополнительное разрешение OAuth, перечислите его в `XUI_VKID_SCOPE`. В настройках входящего VK TURN появится кнопка «Войти через VK ID и создать звонок». Вход подтверждается в VK ID, после чего приглашение попадёт в форму. Сохраните входящее подключение, чтобы применить ссылку. Вставить готовое приглашение можно в той же форме.

## OlcRTC и Ghostlane

Установите или обновите OlcRTC в **Настройки панели → Дополнительные настройки → Установка и обновление компонентов** на Debian, Ubuntu или Arch Linux с systemd. Панель собирает [olcRTC v0.17.0](https://github.com/ghostlane-project/olcrtc/releases/tag/v0.17.0) из коммита `00189effcb03`, указанного в релизе клиента [Ghostlane v1.0.521](https://github.com/ghostlane-project/ghostlane/releases/tag/v1.0.521). Новые установки используют только движок: панель управляет комнатами, ключами, квотами и процессами напрямую. Обновляется только OlcRTC; конфигурация и счётчики остаются в независимом хранилище.

| Сервис | Транспорт для Ghostlane v1.0.521 | Комната |
| --- | --- | --- |
| Jitsi Meet | DataChannel | Адрес существующей комнаты или автоматический адрес на выбранном сервере |
| Салют Jazz | DataChannel | `код:пароль` или автоматическое создание комнаты |
| VK Звонки | VP8 | Приглашение `https://vk.ru/call/join/…` |
| МТС Линк | VP8 | Ссылка на встречу `https://my.mts-link.ru/j/…/…` |
| DION | VP8 | Ссылка на событие или ID комнаты |
| Контур.Толк | DataChannel | Ссылка на комнату с гостевым доступом |

Панель также предлагает сочетания для Яндекс Телемоста, WB Stream и видеотранспорты Jitsi для клиентов на базе Go olcRTC. Для старых клиентов проверяйте поддержку OLC2 и, при использовании SEI или VideoChannel, версию формата кадров OLVC.

После установки откройте **Входящие → Создать подключение** и выберите протокол **OlcRTC**. Во вкладке **Новое подключение** выберите сервис и транспорт. Пустое имя клиента и пустой ключ заполняются автоматически. Во вкладке **Подключения** можно редактировать клиентов, копировать ссылки `olcrtc://` и показывать QR-коды. Во вкладке **По умолчанию** задайте сервис, транспорт, DNS, адрес Jitsi и длительность сеанса для новых подключений. UDP через туннель доступен с VP8 и с DataChannel в Салют Jazz.

### Переход существующей установки на управление OlcRTC из панели

В установке и обновлении компонентов доступна предварительная проверка и кнопка подготовки переноса. Панель проверяет сборку OlcRTC, сохраняет независимую копию конфигурации на момент запроса в `/var/lib/3x-ui/olcrtc-migration/snapshots/` и показывает, совпадает ли копия с последней проверенной конфигурацией. После изменения комнат, ключей или счётчиков можно подготовить новую копию; прежние защищённые копии не перезаписываются и не удаляются автоматически. Эти файлы содержат ключи — доступ к ним должен оставаться только у администратора.

Для завершения перехода нажмите **Перенести в панель** в настройках компонентов. Панель остановит проверенную службу Manager, перенесёт последнюю сохранённую конфигурацию и запустит собственные изолированные комнаты. При успешном запуске отдельная служба и бинарник Manager удаляются, прежняя конфигурация сохраняется как резерв. Нативный runtime требует разрешённого IPv4 forwarding и IPv4 DNS на порту 53.

Подробности текущего состояния [перехода на нативное управление OlcRTC](docs/olcrtc-native-migration-ru.md).

## Благодарности

Особая благодарность авторам и участникам проектов, на которых основана панель и её ключевые возможности:

- [MHSanaei / 3x-ui](https://github.com/MHSanaei/3x-ui) — исходная кодовая база панели.
- [Hiddify / hiddify-core](https://github.com/hiddify/hiddify-core) и [hiddify-sing-box](https://github.com/hiddify/hiddify-sing-box) — основа модифицированного ядра.
- [XTLS / RealiTLScanner](https://github.com/XTLS/RealiTLScanner) — идея поиска подходящих SNI по соседним IP и проверки TLS-сертификатов.
- [XTLS / Xray-core](https://github.com/XTLS/Xray-core) — ядро Xray, совместимость и решения для сетевого стека.
- [SagerNet / sing-box](https://github.com/SagerNet/sing-box) — сетевое ядро и реализации протоколов.
- [telemt / telemt](https://github.com/telemt/telemt) — сервер MTProto.
- [Mekotofeuka / MTPROTO_FIX_By_MEKO](https://github.com/Mekotofeuka/MTPROTO_FIX_By_MEKO) — идеи защиты и исправления MTProto.
- [WINGS-N / 3x-ui](https://github.com/WINGS-N/3x-ui) — идеи и решения для интеграции VK TURN-прокси.
- [Liafanx / MTProxyL](https://github.com/Liafanx/MTProxyL) — HTML-шаблоны сайтов-приманок.

Дополнительная благодарность авторам сторонних протоколов, интеграций и компонентов, используемых проектом:

[WINGS-N / vk-turn-proxy](https://github.com/WINGS-N/vk-turn-proxy), [AmneziaWG](https://github.com/amnezia-vpn/amneziawg-go), [NaïveProxy](https://github.com/klzgrad/naiveproxy), [Mieru](https://github.com/enfein/mieru), [Sudoku](https://github.com/SUDOKU-ASCII/sudoku), [Hysteria](https://github.com/HyNetworks/hysteria), [PingTunnel](https://github.com/esrrhs/pingtunnel), [TrustTunnel](https://github.com/TrustTunnel/TrustTunnel), [DNSTT](https://github.com/NNdroid/dnstt), [OxiDNS](https://github.com/svenshi/oxidns), [TUIC](https://github.com/EAimTY/tuic), [OpenFlux](https://github.com/p1neappleXpress/OpenFlux), [FPTN](https://github.com/fptn-project/fptn).

Часть проектов послужила источником идей или кода, другие интегрируются как отдельные компоненты. Лицензии и уведомления об авторстве сторонних материалов сохранены.

Лицензия панели: [GPL-3.0](LICENSE).
