// Translator source. One tab-separated record per message in English, Russian,
// Spanish, Chinese, Korean and Turkish. Keep placeholders in every column.
// User records, model output and receipts never belong in this table.
export const messages = `
Order account	Счёт для ордеров	Cuenta de órdenes	下单账户	주문 계좌	Emir hesabı
equity	капитал	patrimonio	权益	순자산	özkaynak
Pause quotes	Приостановить котировки	Pausar cotizaciones	暂停行情	시세 일시 정지	Fiyatları duraklat
Resume quotes	Возобновить котировки	Reanudar cotizaciones	恢复行情	시세 재개	Fiyatları sürdür
Candle backtest	Тест по свечам	Prueba con velas	K 线回测	캔들 백테스트	Mum testi
Costs and risk	Расходы и риск	Costes y riesgo	成本与风险	비용 및 위험	Maliyet ve risk
Oldest sample	Макс. возраст данных	Muestra más antigua	最旧样本	가장 오래된 샘플	En eski örnek
Simulation only	Только симуляция	Solo simulación	仅模拟	시뮬레이션 전용	Yalnızca simülasyon
First entry (UTC)	Первый вход (UTC)	Primera entrada (UTC)	首次入场 (UTC)	첫 진입 (UTC)	İlk giriş (UTC)
Last entry (UTC)	Последний вход (UTC)	Última entrada (UTC)	最后入场 (UTC)	마지막 진입 (UTC)	Son giriş (UTC)
Recorded days	Дней с записями	Días registrados	有记录天数	기록 일수	Kayıtlı günler
Missing days	Дней без данных	Días sin datos	缺失天数	누락 일수	Eksik günler
Enter an ordered UTC range.	Укажите границы периода UTC по порядку.	Introduce un intervalo UTC en orden.	请按顺序输入 UTC 时间范围。	UTC 기간을 순서대로 입력하세요.	UTC aralığını sırayla girin.
No local recordings in this range.	Нет локальных записей за этот период.	No hay registros locales en este intervalo.	此范围内没有本地记录。	이 기간의 로컬 기록이 없습니다.	Bu aralıkta yerel kayıt yok.
No sample times in this range.	Нет точек выборки за этот период.	No hay muestras en este intervalo.	此范围内没有采样时间。	이 기간에 표본 시각이 없습니다.	Bu aralıkta örnekleme zamanı yok.
Editor entries and exits	Входы и выходы из редактора	Entradas y salidas del editor	编辑器入场和离场	편집기 진입 및 청산	Editör girişleri ve çıkışları
Reference entries · custom exits	Эталонные входы · свои выходы	Entradas de referencia · salidas personalizadas	参考入场 · 自定义离场	기준 진입 · 사용자 지정 청산	Referans girişleri · özel çıkışlar
Custom exits	Свои выходы	Salidas personalizadas	自定义离场	사용자 지정 청산	Özel çıkışlar
Every 2 hours from 00:45 UTC. Signals at 15 min closes. No trailing or partial exits.	Каждые 2 часа с 00:45 UTC. Сигналы при закрытии 15-минутных свечей. Без трейлинга и частичных выходов.	Cada 2 horas desde las 00:45 UTC. Señales al cierre de velas de 15 min. Sin salidas dinámicas ni parciales.	从 UTC 00:45 起每两小时一次。每 15 分钟收盘时检查信号。不支持跟踪或部分离场。	00:45 UTC부터 2시간마다. 15분봉 마감 시 신호를 확인합니다. 추적 및 부분 청산은 지원하지 않습니다.	00:45 UTC'den itibaren 2 saatte bir. Sinyaller 15 dk kapanışlarında. Takip eden veya kısmi çıkış yok.
Maximum oracle age for funding	Максимальный возраст цены оракула для финансирования	Antigüedad máxima del oráculo para financiación	资金费率预言机价格最长时效	펀딩 오라클 최대 경과 시간	Fonlama için azami oracle yaşı
Sampled oracle	Выборочные данные оракула	Oráculo muestreado	采样预言机	샘플링된 오라클	Örneklenmiş oracle
Oracle age	Возраст цены оракула	Antigüedad del oráculo	预言机价格年龄	오라클 경과 시간	Oracle yaşı
December 3–9 uses 30 s samples with gaps. Depth still expires after 3 s.	3–9 декабря данные с шагом 30 с и пропусками. Глубина действительна 3 с.	Del 3 al 9 de diciembre hay muestras cada 30 s con lagunas. La profundidad caduca a los 3 s.	12月3日至9日每30秒采样，存在缺口。深度仍在3秒后过期。	12월 3~9일은 30초 간격 표본에 누락이 있습니다. 호가 유효 기간은 3초입니다.	3–9 Aralık örnekleri 30 sn aralıklıdır ve boşluklar içerir. Derinlik 3 sn sonra geçersizdir.
Continuous portfolio	Непрерывный портфель	Cartera continua	连续投资组合	연속 포트폴리오	Sürekli portföy
Partial exit	Частичный выход	Salida parcial	部分平仓	부분 청산	Kısmi çıkış
Trailing stop	Скользящий стоп	Stop dinámico	追踪止损	추적 손절	İz süren stop
Range end	Конец периода	Fin del intervalo	区间结束	기간 종료	Aralık sonu
Skipped entries	Пропущено входов	Entradas omitidas	跳过的入场	건너뛴 진입	Atlanan girişler
Remaining	Остаток	Restante	剩余	잔여	Kalan
Depth wait	Ожидание глубины	Espera de profundidad	等待深度	호가 대기	Derinlik bekleme
Close by (UTC)	Закрыть до (UTC)	Cerrar antes de (UTC)	最晚平仓时间 (UTC)	청산 기한 (UTC)	Kapanış zamanı (UTC)
Example	Пример	Ejemplo	示例	예제	Örnek
Editor	Редактор	Editor	编辑器	편집기	Düzenleyici
One position at a time. Signals and ATR(14) update on 15 min closes. Tick exits can wait up to 3 s for depth. All days required.	Одна позиция. Сигналы и ATR(14) обновляются при закрытии 15-минутных свечей. Выход по тикам ждёт глубину до 3 с. Нужны все дни.	Una posición a la vez. Señales y ATR(14) al cierre de cada vela de 15 min. Las salidas esperan hasta 3 s de profundidad. Se requieren todos los días.	一次持有一个仓位。每15分钟收盘时更新信号和ATR(14)。逐笔平仓最多等待3秒深度。需要所有日期的记录。	한 번에 한 포지션만 유지합니다. 15분봉 마감에 신호와 ATR(14)을 갱신합니다. 틱 청산은 호가를 최대 3초 기다립니다. 모든 날짜가 필요합니다.	Tek pozisyon. Sinyaller ve ATR(14) her 15 dakikalık kapanışta güncellenir. Çıkışlar derinlik için en fazla 3 sn bekler. Tüm günler gereklidir.
Check the script and continuous coverage of ticks, depth and funding.	Проверьте скрипт и непрерывность сделок, глубины и ставок финансирования.	Comprueba el script y la cobertura continua de ticks, profundidad y financiación.	请检查脚本及逐笔交易、深度和资金费率的连续性。	스크립트와 틱, 호가, 펀딩의 연속성을 확인하세요.	Betiği ve kesintisiz işlem, derinlik ve fonlama verilerini kontrol edin.
Historical tick replay	Исторический повтор по сделкам	Reproducción histórica por tick	历史逐笔回放	과거 틱 재생	Geçmiş işlem tekrarı
Run replay	Запустить повтор	Iniciar reproducción	开始回放	재생 시작	Tekrarı başlat
Editor entries only	Только входы из редактора	Solo entradas del editor	仅编辑器入场信号	편집기 진입만	Yalnızca düzenleyici girişleri
Independent trials every 2 hours from 00:45 UTC. Fixed exits replace script exits.	Независимые пробы с 00:45 UTC каждые 2 часа. Вместо выходов скрипта используются заданные выходы.	Pruebas independientes cada 2 horas desde las 00:45 UTC. Las salidas fijas sustituyen a las del script.	从 UTC 00:45 起每两小时独立测试一次。固定退出规则替代脚本退出规则。	UTC 00:45부터 2시간마다 독립 시험을 합니다. 스크립트 청산 대신 고정 청산을 사용합니다.	00:45 UTC’den itibaren 2 saatte bir bağımsız deneme. Betik çıkışları yerine sabit çıkışlar kullanılır.
Ticks use five levels and hourly funding. Candles use 1 bp per 8 hours. Excluded trials do not count.	Сделки используют пять уровней и почасовое финансирование. Для свечей ставка 1 б.п. за 8 часов. Исключённые пробы не учитываются.	Los ticks usan cinco niveles y financiación por hora. Las velas usan 1 pb cada 8 horas. Las pruebas excluidas no cuentan.	逐笔回放使用五档深度和每小时资金费。K 线每八小时使用一个基点。排除的测试不计入。	틱은 5단계 호가와 시간별 펀딩을 사용합니다. 캔들은 8시간당 1bp입니다. 제외된 시험은 집계하지 않습니다.	İşlemler beş kademe ve saatlik fonlama kullanır. Mumlar 8 saatte 1 baz puan kullanır. Hariç tutulan denemeler sayılmaz.
Tick net	Итог по сделкам	Neto por ticks	逐笔净额	틱 순손익	İşlem neti
Candle net	Итог по свечам	Neto por velas	K 线净额	캔들 순손익	Mum neti
No fresh settlement price.	Нет свежей расчётной цены.	Sin precio de liquidación reciente.	无最新结算价格。	최신 정산가가 없습니다.	Güncel uzlaşma fiyatı yok.
Entry depth unavailable or insufficient.	Нет глубины для входа или её недостаточно.	Profundidad de entrada no disponible o insuficiente.	入场深度不可用或不足。	진입 호가가 없거나 부족합니다.	Giriş derinliği yok veya yetersiz.
Exit depth unavailable or insufficient.	Нет глубины для выхода или её недостаточно.	Profundidad de salida no disponible o insuficiente.	退出深度不可用或不足。	청산 호가가 없거나 부족합니다.	Çıkış derinliği yok veya yetersiz.
No entry signals at the sampled times.	Нет сигналов входа в выбранные моменты.	Sin señales de entrada en los momentos de muestreo.	采样时刻无入场信号。	표본 시점에 진입 신호가 없습니다.	Örnekleme anlarında giriş sinyali yok.
Replay unavailable. Check the dataset and strategy.	Повтор недоступен. Проверьте данные и стратегию.	Reproducción no disponible. Revisa los datos y la estrategia.	回放不可用。请检查数据和策略。	재생할 수 없습니다. 데이터와 전략을 확인하세요.	Tekrar kullanılamıyor. Verileri ve stratejiyi kontrol edin.
Quota and billing data unavailable.	Данные о лимитах и расходах недоступны.	Los datos de límites y facturación no están disponibles.	配额和账单数据不可用。	할당량 및 청구 데이터를 사용할 수 없습니다.	Kota ve fatura bilgilerine ulaşılamıyor.
Unconfirmed requests this month ({count}).	Неподтверждённые запросы за месяц ({count}).	Solicitudes sin confirmar este mes ({count}).	本月未确认的请求数为 {count}。	이번 달 미확인 요청은 {count}건입니다.	Bu ayki doğrulanmamış istekler ({count}).
Usage includes {day} reserved today and {month} this month.	В расходах учтены резервы за сегодня ({day}) и за месяц ({month}).	El uso incluye reservas de {day} hoy y {month} este mes.	用量已包含今日预留的 {day} 和本月预留的 {month}。	사용량에 오늘 예약된 {day} 및 이번 달 예약된 {month}가 포함됩니다.	Kullanıma bugün ayrılan {day} ve bu ay ayrılan {month} dahildir.
Check provider billing before retrying.	Перед повтором проверьте списания у провайдера.	Revisa la facturación del proveedor antes de volver a intentarlo.	重试前请核对提供商的账单。	다시 시도하기 전에 제공업체의 청구 내역을 확인하세요.	Yeniden denemeden önce sağlayıcının faturasını kontrol edin.
The USD cap blocks new requests because an earlier request has no verified cost limit.	Лимит в USD блокирует новые запросы, так как предельная стоимость предыдущего запроса не подтверждена.	El límite en USD bloquea nuevas solicitudes porque no se ha verificado el coste máximo de una solicitud anterior.	先前请求的费用上限尚未核实，美元限额已阻止新请求。	이전 요청의 최대 비용이 확인되지 않아 USD 한도에 따라 새 요청이 차단됩니다.	Önceki bir isteğin azami maliyeti doğrulanmadığından USD sınırı yeni istekleri engelliyor.
Restore blocked. Keep both copies and stop automation until you reconcile pending orders, payments and charges.	Восстановление заблокировано. Сохраните обе копии и остановите автоматизацию до сверки незавершённых ордеров, платежей и списаний.	Restauración bloqueada. Conserva ambas copias y detén la automatización hasta conciliar las órdenes, pagos y cargos pendientes.	恢复已被阻止。请保留两份副本并暂停自动化，直至核对完待处理的订单、付款和扣费。	복원이 차단되었습니다. 두 사본을 모두 보관하고 미결 주문, 결제 및 청구 내역을 대조할 때까지 자동화를 중지하세요.	Geri yükleme engellendi. Her iki kopyayı da saklayın ve bekleyen emirleri, ödemeleri ve ücretleri doğrulayana kadar otomasyonu durdurun.
Evidence	Основание	Evidencia	依据	근거	Kanıt
Use Rules, Review first and Run once for Testnet evidence.	Для тестовой сети выберите правила, проверку и один запуск.	Usa reglas, revisión previa y una ejecución en la red de prueba.	测试网依据需选择规则、先审核和运行一次。	테스트넷 근거에는 규칙, 사전 검토 및 한 번 실행을 선택하세요.	Test ağı kanıtı için Kurallar, Önce incele ve Bir kez çalıştır seçeneklerini kullanın.
Enter an order amount within the Task limit.	Введите сумму ордера в пределах лимита задачи.	Introduce un importe dentro del límite de la tarea.	请输入任务限额内的订单金额。	작업 한도 내에서 주문 금액을 입력하세요.	Görev sınırı içinde bir emir tutarı girin.
Enter a limit price.	Введите лимитную цену.	Introduce un precio límite.	请输入限价。	지정가를 입력하세요.	Limit fiyatı girin.
Allow Tasks	Разрешить задачи	Permitir tareas	允许任务	작업 허용	Görevlere izin ver
Allow AI agents	Разрешить ИИ-агентов	Permitir agentes de IA	允许 AI 智能体	AI 에이전트 허용	YZ ajanlarına izin ver
Allow Tasks & AI agents	Разрешить задачи и ИИ-агентов	Permitir tareas y agentes de IA	允许任务和 AI 智能体	작업 및 AI 에이전트 허용	Görevlere ve YZ ajanlarına izin ver
Assigned AI agents	Назначенные ИИ-агенты	Agentes de IA asignados	已分配的 AI 智能体	지정된 AI 에이전트	Atanan YZ ajanları
Automation limits	Лимиты автоматизации	Límites de automatización	自动化限额	자동화 한도	Otomasyon sınırları
Swaps and orders only · No withdrawals	Только обмены и ордера · Без вывода	Solo intercambios y órdenes · Sin retiros	仅限兑换和下单 · 不可提现	스왑 및 주문만 가능 · 출금 불가	Yalnız takas ve emirler · Çekim yok
Owner password required for every send · No automation	Пароль владельца для каждого перевода · Без автоматизации	Contraseña del propietario en cada envío · Sin automatización	每次转账需所有者密码 · 不可自动化	송금마다 소유자 비밀번호 필요 · 자동화 불가	Her gönderimde sahip parolası gerekir · Otomasyon yok
Trading key	Торговый ключ	Clave de trading	交易密钥	거래 키	İşlem anahtarı
Trading key address	Адрес торгового ключа	Dirección de la clave de trading	交易密钥地址	거래 키 주소	İşlem anahtarı adresi
Private trading key (encrypted)	Закрытый торговый ключ (зашифрован)	Clave privada de trading (cifrada)	交易私钥（加密）	거래 개인 키(암호화됨)	Özel işlem anahtarı (şifreli)
Key approved	Ключ одобрен	Clave aprobada	密钥已批准	키 승인됨	Anahtar onaylandı
Key unapproved	Ключ не одобрен	Clave sin aprobar	密钥未批准	키 미승인	Anahtar onaylanmadı
Rotate key	Заменить ключ	Rotar clave	轮换密钥	키 교체	Anahtarı yenile
Generate key	Создать ключ	Generar clave	生成密钥	키 생성	Anahtar oluştur
Approve key	Одобрить ключ	Aprobar clave	批准密钥	키 승인	Anahtarı onayla
Approve the trading key	Одобрите торговый ключ	Aprueba la clave de trading	请批准交易密钥	거래 키를 승인하세요	İşlem anahtarını onaylayın
Trading key created	Торговый ключ создан	Clave de trading creada	交易密钥已创建	거래 키 생성됨	İşlem anahtarı oluşturuldu
Trading key creation failed	Не удалось создать торговый ключ	Error al crear la clave de trading	交易密钥创建失败	거래 키 생성 실패	İşlem anahtarı oluşturulamadı
Key approval failed	Не удалось одобрить ключ	Error al aprobar la clave	密钥批准失败	키 승인 실패	Anahtar onaylanamadı
Trading keys sign orders. Tasks run strategies. AI agents provide signals.	Торговые ключи подписывают ордера. Задачи запускают стратегии. ИИ-агенты дают сигналы.	Las claves firman órdenes. Las tareas ejecutan estrategias. Los agentes de IA aportan señales.	交易密钥签署订单。任务运行策略。AI 智能体提供信号。	거래 키는 주문에 서명하고 작업은 전략을 실행하며 AI 에이전트는 신호를 제공합니다.	İşlem anahtarları emirleri imzalar. Görevler stratejileri çalıştırır. YZ ajanları sinyal verir.
Cancel after 1 min	Отменить через 1 мин	Cancelar tras 1 min	1 分钟后取消	1분 후 취소	1 dk sonra iptal et
Running strategies	Активные стратегии	Estrategias activas	运行中的策略	실행 중인 전략	Çalışan stratejiler
AI & Tasks	ИИ и задачи	IA y tareas	AI 与任务	AI 및 작업	YZ ve Görevler
Manage trading Tasks	Управление торговыми задачами	Gestionar tareas de trading	管理交易任务	거래 작업 관리	İşlem görevlerini yönet
Bar replay assumes full fills with no fees, queue or latency. Stops take priority. Intrabar entries require a confirming close for profit targets.	При воспроизведении свечей заявки исполняются полностью без комиссий, очереди и задержек. Стопы имеют приоритет. Для входа внутри свечи фиксация прибыли требует подтверждения на закрытии.	La reproducción de velas supone ejecución completa sin comisiones, cola ni latencia. Los stops tienen prioridad. Las entradas dentro de la vela requieren un cierre de confirmación para tomar ganancias.	K 线回放假设订单全部成交，不计手续费、排队或延迟。止损优先。若在 K 线内入场，止盈需要收盘确认。	봉 재생은 수수료, 대기열, 지연 없이 전량 체결된다고 가정합니다. 손절이 우선입니다. 봉 중간에 진입하면 익절을 위해 종가 확인이 필요합니다.	Mum tekrarı, komisyon, sıra veya gecikme olmadan tam gerçekleşme varsayar. Zarar durdurma önceliklidir. Mum içi girişlerde kâr almak için kapanış teyidi gerekir.
Lock	Заблокировать	Bloquear	锁定	잠금	Kilitle
Amount	Сумма	Importe	数量	수량	Tutar
Approval	Разрешение	Autorización	授权	승인	Onay
Details	Подробности	Detalles	详情	상세	Detaylar
History	История	Historial	历史	기록	Geçmiş
Minimum	Минимум	Mínimo	最低数量	최소 수량	Minimum
Network	Сеть	Red	网络	네트워크	Ağ
Orders	Заявки	Órdenes	订单	주문	Emirler
Pair	Пара	Par	交易对	거래쌍	Parite
Pay	Отдать	Pagar	支付	지불	Öde
Quote	Котировка	Cotizar	获取报价	견적	Fiyat al
Receive	Получить	Recibir	接收	수령	Al
Received	Получено	Recibido	已收到	수령 완료	Alındı
Reconcile	Проверить статус	Verificar estado	核对状态	상태 확인	Mutabakat yap
Signature	Подпись	Firma	签名	서명	İmza
Check feed	Проверить поток	Verificar datos	检查行情	시세 확인	Veri akışını kontrol et
Delay (ms)	Задержка (мс)	Retardo (ms)	延迟（毫秒）	지연 시간(ms)	Gecikme (ms)
Size ahead	Объём в очереди впереди	Volumen por delante	前方排队量	앞선 주문 수량	Öndeki emir miktarı
Slippage	Проскальзывание	Deslizamiento	滑点	슬리피지	Kayma
Swap	Обмен	Intercambiar	兑换	스왑	Takas
atomic units	минимальных единиц	unidades mínimas	最小单位	최소 단위	atomik birim
Confirmed	Подтверждено	Confirmada	已确认	확인됨	Onaylandı
Simulation failed	Симуляция не прошла	Simulación fallida	模拟失败	시뮬레이션 실패	Simülasyon başarısız
Status unknown	Статус неизвестен	Estado desconocido	状态未知	상태 알 수 없음	Durum bilinmiyor
Signing	Подписание	Firmando	正在签名	서명 중	İmzalanıyor
Signed	Подписано	Firmada	已签名	서명됨	İmzalandı
Submitting	Отправка	Enviando	正在提交	제출 중	Gönderiliyor
Submitted	Отправлено	Enviada	已提交	제출됨	Gönderildi
Ranges	Диапазоны	Rangos	区间	구간	Aralıklar
Testnet	Тестнет	Testnet	测试网	테스트넷	Test ağı
Markets	Рынки	Mercados	市场	마켓	Piyasalar
Funding	Фандинг	Financiación	资金费率	펀딩비	Fonlama
Max leverage	Макс. плечо	Apalancamiento máx.	最大杠杆	최대 레버리지	Maks. kaldıraç
Positions	Позиции	Posiciones	持仓	포지션	Pozisyonlar
No open positions	Нет открытых позиций	Sin posiciones abiertas	暂无持仓	미결 포지션 없음	Açık pozisyon yok
Symbol	Инструмент	Símbolo	合约	종목	Sembol
Entry price	Цена входа	Precio de entrada	开仓均价	진입 가격	Giriş fiyatı
PnL	PnL	PnL	盈亏	손익	K/Z
Side	Сторона	Lado	方向	방향	Yön
Long	Лонг	Largo	做多	롱	Uzun
Short	Шорт	Corto	做空	숏	Kısa
Leverage	Плечо	Apalancamiento	杠杆	레버리지	Kaldıraç
Time in force	Срок действия	Vigencia	有效方式	주문 유효 조건	Geçerlilik süresi
Notional	Объём	Nocional	名义价值	명목 가치	Nominal değer
Estimated fee	Ожидаемая комиссия	Comisión estimada	预估手续费	예상 수수료	Tahmini ücret
Submit	Отправить	Enviar	提交	제출	Gönder
Filled	Исполнена	Completada	已成交	체결됨	Gerçekleşti
Rejected	Отклонена	Rechazada	已拒绝	거부됨	Reddedildi
Signer	Подписант	Firmante	签名地址	서명자	İmzalayıcı
Order	Ордер	Orden	下单	주문	Emir
Margin	Маржа	Margen	保证金	증거금	Teminat
Strategy	Стратегия	Estrategia	策略	전략	Strateji
WEN Mining	Майнинг WEN	Minería WEN	WEN 挖矿	WEN 채굴	WEN Madenciliği
Preset	Пресет	Preajuste	预设	프리셋	Ön ayar
Balanced	Сбалансированный	Equilibrado	均衡	균형	Dengeli
Commit	Фиксация	Confirmar	提交	커밋	Taahhüt et
Reveal	Раскрытие	Revelar	揭示	공개	Açıkla
Settle	Расчёт	Liquidar	结算	정산	Sonuçlandır
Claim	Получение	Reclamar	领取	청구	Talep et
SOL	SOL	SOL	SOL	SOL	SOL
Allocation	Распределение	Asignación	分配	할당	Dağılım
Isolated	Изолированная	Aislado	逐仓	격리	İzole
Cross	Кросс	Cruzado	全仓	교차	Çapraz
No conversations	Нет диалогов	Sin conversaciones	暂无对话	대화 없음	Sohbet yok
Set up RPC	Настроить RPC	Configurar RPC	设置 RPC	RPC 설정	RPC kur
Transaction	Транзакция	Transacción	交易	트랜잭션	İşlem
Fee	Комиссия	Comisión	手续费	수수료	Ücret
Change	Изменение	Cambio	变动	변동	Değişim
Partial	Частично	Parcial	部分	일부	Kısmi
View	Открыть	Ver	查看	보기	Görüntüle
Balance	Баланс	Saldo	余额	잔액	Bakiye
Token	Токен	Token	代币	토큰	Token
No recent activity	Нет недавних операций	Sin actividad reciente	暂无近期活动	최근 활동 없음	Son etkinlik yok
Finalized	Подтверждено	Finalizado	已最终确认	확정됨	Kesinleşti
Slot	Слот	Slot	插槽	슬롯	Slot
Updated	Обновлено	Actualizado	更新时间	업데이트됨	Güncellendi
Workspace (optional)	Рабочая область (необязательно)	Espacio de trabajo (opcional)	工作区（可选）	워크스페이스 (선택 사항)	Çalışma alanı (isteğe bağlı)
Code · Interactive	Code · Чат	Code · Interactivo	Code · 交互式	Code · 대화형	Code · Etkileşimli
Project	Проект	Proyecto	项目	프로젝트	Proje
Continue with Google	Продолжить с Google	Continuar con Google	使用 Google 继续	Google로 계속	Google ile devam et
Google Cloud project	Проект Google Cloud	Proyecto de Google Cloud	Google Cloud 项目	Google Cloud 프로젝트	Google Cloud projesi
Region	Регион	Región	地区	지역	Bölge
China · CNY	Китай · CNY	China · CNY	中国 · CNY	중국 · CNY	Çin · CNY
International · USD	Международный · USD	Internacional · USD	国际 · USD	국제 · USD	Uluslararası · USD
ModelStudio · Singapore	ModelStudio · Сингапур	ModelStudio · Singapur	ModelStudio · 新加坡	ModelStudio · 싱가포르	ModelStudio · Singapur
Code	Код	Código	授权码	인증 코드	Kod
Pricing unavailable	Цена недоступна	Precio no disponible	价格不可用	요금 확인 필요	Fiyat bilgisi yok
Add account	Добавить аккаунт	Añadir cuenta	添加账户	계정 추가	Hesap ekle
Search providers	Поиск провайдеров	Buscar proveedores	搜索提供商	제공업체 검색	Sağlayıcı ara
Server	Сервер	Servidor	服务器	서버	Sunucu
Local server	Локальный сервер	Servidor local	本地服务器	로컬 서버	Yerel sunucu
Endpoint	Адрес	Dirección	端点	엔드포인트	Uç nokta
API key (optional)	API-ключ (необязательно)	Clave API (opcional)	API 密钥（可选）	API 키 (선택)	API anahtarı (isteğe bağlı)
Reconnect required	Подключитесь снова	Vuelve a conectar	请重新连接	다시 연결 필요	Yeniden bağlanmak gerekli
Plan access unavailable	План недоступен	Plan no disponible	套餐访问不可用	요금제 접근 불가	Plan erişimi kullanılamıyor
ChatGPT limit reached	Достигнут лимит ChatGPT	Límite de ChatGPT alcanzado	已达 ChatGPT 限额	ChatGPT 한도 도달	ChatGPT sınırına ulaşıldı
ChatGPT unavailable	ChatGPT недоступен	ChatGPT no disponible	ChatGPT 不可用	ChatGPT 사용 불가	ChatGPT kullanılamıyor
Request timed out	Время запроса истекло	Solicitud agotada	请求超时	요청 시간 초과	İstek zaman aşımına uğradı
Model unavailable	Модель недоступна	Modelo no disponible	模型不可用	모델 사용 불가	Model kullanılamıyor
ChatGPT request failed	Ошибка запроса ChatGPT	Falló la solicitud a ChatGPT	ChatGPT 请求失败	ChatGPT 요청 실패	ChatGPT isteği başarısız
Input too long	Слишком длинный ввод	Entrada demasiado larga	输入过长	입력이 너무 김	Giriş çok uzun
Review access	Проверить доступ	Revisar acceso	审核访问	접근 검토	Erişimi incele
Usage unavailable	Данные о расходе недоступны	Uso no disponible	用量不可用	사용량 확인 불가	Kullanım verisi yok
No AI	Без ИИ	Sin IA	不使用 AI	AI 없음	Yapay zeka yok
Connect provider	Подключить провайдера	Conectar proveedor	连接服务商	제공업체 연결	Sağlayıcı bağla
Continue with ChatGPT	Продолжить с ChatGPT	Continuar con ChatGPT	使用 ChatGPT 继续	ChatGPT로 계속	ChatGPT ile devam et
Waiting for sign-in	Ожидание входа	Esperando inicio de sesión	等待登录	로그인 대기 중	Oturum açma bekleniyor
Open sign-in	Войти	Abrir inicio de sesión	打开登录	로그인 열기	Oturum açmayı başlat
Redirect URL	URL возврата	URL de retorno	回调 URL	리디렉션 URL	Yönlendirme URL'si
Reconnect	Переподключить	Reconectar	重新连接	다시 연결	Yeniden bağlan
Finish	Завершить	Finalizar	完成	완료	Bitir
Disconnect	Отключить	Desconectar	断开连接	연결 해제	Bağlantıyı kes
Expires	Истекает	Vence	到期	만료	Bitiş
Used	Использовано	Usado	已用	사용량	Kullanılan
Queued	В очереди	En cola	排队中	대기 중	Kuyrukta
Loading	Загрузка	Cargando	加载中	불러오는 중	Yükleniyor
Completed	Завершено	Completado	已完成	완료	Tamamlandı
Failed	Ошибка	Fallido	失败	실패	Başarısız
Cancelled	Отменено	Cancelado	已取消	취소됨	İptal edildi
Archive	Архив	Archivo	归档	보관함	Arşiv
Add	Добавить	Añadir	添加	추가	Ekle
Active	Активен	Activo	启用	활성	Aktif
Disabled	Отключён	Desactivado	已停用	사용 중지	Devre dışı
Add source	Добавить источник	Añadir fuente	添加来源	출처 추가	Kaynak ekle
Fetch	Загрузить	Obtener	获取	가져오기	Getir
Disable	Отключить	Desactivar	停用	사용 중지	Devre dışı bırak
Stale	Устарело	Desactualizado	已过期	오래됨	Eski
Saved	Сохранено	Guardado	已保存	저장됨	Kaydedildi
Source	Источник	Fuente	来源	출처	Kaynak
Templates	Шаблоны	Plantillas	模板	템플릿	Şablonlar
Timing	Расписание	Horario	时间安排	일정	Zamanlama
Accounts	Счета	Cuentas	账户	계정	Hesaplar
Small	Обычный	Normal	标准	기본	Küçük
Wide	Широкий	Ancho	宽	넓게	Geniş
Credentials	Доступ	Credenciales	凭据	인증 정보	Kimlik bilgileri
Review schedule	Проверить расписание	Revisar horario	审核计划	일정 검토	Programı gözden geçir
Agent settings	Настройки агента	Ajustes del agente	智能体设置	에이전트 설정	Ajan ayarları
Dashboard	Панель	Panel	总览	대시보드	Genel Bakış
Demo	Демо	Demo	演示	데모	Demo
Reset layout	Сбросить вид	Restablecer diseño	重置布局	레이아웃 초기화	Düzeni sıfırla
Done	Готово	Listo	完成	완료	Tamam
Open	Открыть	Abrir	打开	열기	Aç
Setup	Настройка	Configurar	设置	설정	Kurulum
Expand	Развернуть	Ampliar	展开	확장	Genişlet
Size	Размер	Tamaño	尺寸	크기	Boyut
small	Обычный	Normal	标准	기본	küçük
wide	Широкий	Ancho	宽	넓게	geniş
tall	Высокий	Alto	高	높게	uzun
Move	Переместить	Mover	移动	이동	Taşı
Resize	Размер	Redimensionar	调整大小	크기 조절	Yeniden boyutlandır
No tasks	Нет задач	Sin tareas	暂无任务	작업 없음	Görev yok
No headlines	Нет новостей	Sin titulares	暂无新闻	헤드라인 없음	Başlık yok
No activity	Нет событий	Sin actividad	暂无动态	활동 없음	Etkinlik yok
Unavailable	Недоступно	No disponible	不可用	사용 불가	Kullanılamıyor
Reply model	Модель ответа	Modelo de respuesta	回复模型	응답 모델	Yanıt modeli
Use agent default	Как у агента	Usar modelo del agente	使用智能体默认设置	에이전트 기본값 사용	Ajan varsayılanını kullan
Provider unavailable	Провайдер недоступен	Proveedor no disponible	提供商不可用	제공자 사용 불가	Sağlayıcı kullanılamıyor
Configure	Настроить	Configurar	配置	구성	Yapılandır
Options	Параметры	Opciones	选项	옵션	Seçenekler
Instructions	Инструкции	Instrucciones	指令	지침	Talimatlar
Provider	Провайдер	Proveedor	提供商	제공자	Sağlayıcı
Model	Модель	Modelo	模型	모델	Model
Name	Имя	Nombre	名称	이름	Ad
New agent	Новый агент	Nuevo agente	新建智能体	새 에이전트	Yeni ajan
Create agent	Создать агента	Crear agente	创建智能体	에이전트 생성	Ajan oluştur
Save agent	Сохранить	Guardar agente	保存智能体	에이전트 저장	Ajanı kaydet
Reload	Обновить	Recargar	重新加载	다시 불러오기	Yenile
Fact	Факт	Dato	记忆	기억	Bilgi
Strategies	Стратегии	Estrategias	策略	전략	Stratejiler
New chat	Новый чат	Nuevo chat	新建聊天	새 채팅	Yeni sohbet
Get API key	Получить ключ API	Obtener clave API	获取 API 密钥	API 키 받기	API anahtarı al
All positions	Все позиции	Todas las posiciones	所有持仓	모든 포지션	Tüm pozisyonlar
Check amount and price	Проверьте сумму и цену	Revisa el importe y el precio	请检查金额和价格	금액과 가격을 확인하세요	Tutarı ve fiyatı kontrol edin
Quote unavailable	Котировка недоступна	Cotización no disponible	暂无报价	시세를 확인할 수 없습니다	Fiyat teklifi alınamıyor
Live orders unavailable	Реальные заявки недоступны	Órdenes reales no disponibles	实盘订单不可用	실거래 주문 불가	Canlı emirler kullanılamıyor
3 spenders · per spender	3 контракта · на каждый	3 contratos · por contrato	3 个合约 · 每个合约	계약 3개 · 계약당	3 sözleşme · sözleşme başına
Legacy bridge	Старый мост	Puente anterior	旧版桥	기존 브리지	Eski köprü
Faucet	Кран	Grifo	水龙头	테스트 토큰	Musluk
Owner funding	Средства владельца	Fondos del titular	所有者资金	소유자 자금	Sahip fonları
Owner wallet	Кошелёк владельца	Billetera del titular	所有者钱包	소유자 지갑	Sahip cüzdanı
Check trading access in Exchanges	Проверьте доступ к торговле в разделе «Биржи»	Comprueba el acceso en Bolsas	在交易所中检查交易权限	거래소에서 거래 권한 확인	Borsalarda işlem erişimini kontrol edin
One start approved for this session · up to 1 hour	Разрешён один запуск в этом сеансе · до 1 часа	Un inicio autorizado en esta sesión · hasta 1 h	此会话已批准一次启动 · 最长 1 小时	이 세션에서 한 번 시작 승인 · 최대 1시간	Bu oturumda tek başlatma onaylandı · en fazla 1 saat
Masked · one request · $0	Маскировка · один запрос · $0	Enmascarado · una solicitud · $0	已脱敏 · 一次请求 · $0	마스킹 · 요청 1회 · $0	Maskeli · tek istek · $0
Send once	Отправить один раз	Enviar una vez	发送一次	한 번 전송	Bir kez gönder
Headline	Заголовок	Titular	标题	제목	Başlık
Manual · $0	Вручную · $0	Manual · $0	手动 · $0	수동 · $0	Elle · $0
6 runs · 24h · $0	6 запусков · 24 ч · $0	6 ejecuciones · 24 h · $0	6 次运行 · 24 小时 · $0	6회 실행 · 24시간 · $0	6 çalıştırma · 24 saat · $0
Wait one interval before starting	Подождать один интервал до запуска	Esperar un intervalo antes de iniciar	等待一个间隔后启动	첫 실행 전 한 주기 대기	Başlamadan önce bir aralık bekle
Revision	Редакция	Revisión	修订版	버전	Sürüm
Approve one start · up to 1 hour	Разрешить один запуск · до 1 часа	Autorizar un inicio · hasta 1 h	批准一次启动 · 最长 1 小时	한 번 시작 승인 · 최대 1시간	Tek başlatmayı onayla · en fazla 1 saat
Shared	Общий баланс	Compartido	共享余额	공유 잔액	Ortak bakiye
Perps available	Доступно для бессрочных контрактов	Disponible para perpetuos	永续可用	무기한 가용액	Sürekli vadeli kullanılabilir
Perps equity	Капитал в бессрочных контрактах	Patrimonio en perpetuos	永续权益	무기한 순자산	Sürekli vadeli öz sermaye
Unheld USDC	Незарезервированные USDC	USDC sin retener	未冻结 USDC	미보류 USDC	Blokesiz USDC
Google account	Аккаунт Google	Cuenta de Google	Google 帐号	Google 계정	Google hesabı
Preference	Настройка	Preferencia	偏好设置	환경설정	Tercih
Grant attached	Разрешение выдано	Permiso asociado	已关联授权	권한 연결됨	İzin bağlı
Remove this saved connection from Fased? Your provider account and history will remain.	Удалить сохранённое подключение из Fased? Аккаунт провайдера и история сохранятся.	¿Eliminar esta conexión guardada de Fased? Se conservarán tu cuenta del proveedor y el historial.	要从 Fased 移除此已保存的连接吗？你的服务商账号和历史记录将保留。	Fased에서 이 연결을 삭제할까요? 제공업체 계정과 기록은 유지됩니다.	Bu kayıtlı bağlantı Fased'den kaldırılsın mı? Sağlayıcı hesabınız ve geçmişiniz korunur.
Tasks losing access	Задачи, которые потеряют доступ	Tareas que perderán el acceso	将失去访问权限的任务	접근 권한을 잃는 작업	Erişimi kaybedecek görevler
Node	Узел	Nodo	节点	노드	Düğüm
Assignments	Назначения	Asignaciones	分配项	할당	Atamalar
No replacement will be selected.	Замена не будет выбрана автоматически.	No se elegirá un sustituto.	系统不会自动选择替代项。	대체 항목은 선택되지 않습니다.	Yerine başka bir seçenek atanmaz.
Sharing ends before run	Доступ к данным истекает до запуска	El permiso para compartir caduca antes de la ejecución	共享授权将在运行前到期	실행 전 공유 권한 만료	Paylaşım izni çalıştırmadan önce sona eriyor
Task ends before run	Срок задачи истекает до запуска	La tarea caduca antes de la ejecución	任务将在运行前到期	실행 전 작업 만료	Görev çalıştırmadan önce sona eriyor
Sharing required	Нужен доступ к данным	Se requiere permiso para compartir	需要共享授权	공유 권한 필요	Paylaşım izni gerekli
Limit reached	Лимит исчерпан	Límite alcanzado	已达上限	한도 도달	Sınıra ulaşıldı
Review required	Нужна проверка	Revisión necesaria	需要审核	검토 필요	İnceleme gerekli
One start approved	Разрешён один запуск	Una ejecución autorizada	已批准运行一次	한 번 실행 승인됨	Tek çalıştırma onaylandı
Sharing ends	Доступ к данным истекает	Fin del permiso para compartir	共享授权到期	공유 만료	Paylaşım bitişi
Start by	Запустить до	Iniciar antes de	最晚启动时间	시작 기한	Son başlatma zamanı
Task ends	Задача истекает	Fin de la tarea	任务到期	작업 만료	Görev bitişi
active	активна	activa	运行中	활성	etkin
stopped	остановлена	detenida	已停止	중지됨	durduruldu
killed	принудительно остановлена	detenida a la fuerza	已强制停止	강제 종료됨	zorla durduruldu
error	ошибка	error	错误	오류	hata
No linked chats, agents, preferences or Tasks.	Нет связанных чатов, агентов, настроек или задач.	No hay chats, agentes, preferencias ni tareas vinculados.	未关联聊天、智能体、偏好设置或任务。	연결된 채팅, 에이전트, 환경설정 또는 작업이 없습니다.	Bağlı sohbet, ajan, tercih veya görev yok.
Could not verify linked work. Refresh and try again.	Не удалось проверить связи. Обновите и повторите попытку.	No se pudieron verificar los vínculos. Actualiza e inténtalo de nuevo.	无法验证关联项。请刷新后重试。	연결 항목을 확인할 수 없습니다. 새로고침 후 다시 시도하세요.	Bağlantılar doğrulanamadı. Yenileyip tekrar deneyin.
Checking linked work…	Проверка связей…	Verificando vínculos…	正在检查关联项…	연결 항목 확인 중…	Bağlantılar kontrol ediliyor…
No matching providers	Подходящих провайдеров нет	No hay proveedores coincidentes	没有匹配的提供商	일치하는 제공업체 없음	Eşleşen sağlayıcı yok
Other providers	Другие провайдеры	Otros proveedores	其他提供商	기타 제공업체	Diğer sağlayıcılar
Google Cloud project ID	Идентификатор проекта Google Cloud	ID del proyecto de Google Cloud	Google Cloud 项目 ID	Google Cloud 프로젝트 ID	Google Cloud proje kimliği
Closed bars	Закрытые свечи	Velas cerradas	已收盘的 K 线	마감된 캔들	Kapanmış mumlar
AI analysis	Анализ ИИ	Análisis con IA	AI 分析	AI 분석	Yapay zekâ analizi
AI classification	Классификация ИИ	Clasificación con IA	AI 分类	AI 분류	Yapay zekâ sınıflandırması
AI generation	Генерация ИИ	Generación con IA	AI 生成	AI 생성	Yapay zekâ ile üretim
Add node	Добавить узел	Añadir nodo	添加节点	노드 추가	Düğüm ekle
Local · 6 runs · 24h · $0	Только локальные данные · 6 запусков · 24 часа · без платных вызовов	Solo datos locales · 6 ejecuciones · 24 horas · sin inferencia de pago	仅限本地数据 · 6 次运行 · 24 小时 · 无付费推理	로컬 근거만 사용 · 6회 실행 · 24시간 · 유료 추론 없음	Yalnızca yerel veriler · 6 çalıştırma · 24 saat · ücretli çıkarım yok
Fased Chat uses an Anthropic API key with separate billing.	Чат Fased использует ключ API Anthropic с отдельной оплатой.	El chat de Fased usa una clave de API de Anthropic con facturación aparte.	Fased 聊天使用单独计费的 Anthropic API 密钥。	Fased 채팅에는 별도로 청구되는 Anthropic API 키가 사용됩니다.	Fased sohbeti ayrı ücretlendirilen bir Anthropic API anahtarı kullanır.
Use your subscription separately in Claude Code	Используйте подписку отдельно в Claude Code	Usa tu suscripción por separado en Claude Code	在 Claude Code 中单独使用订阅	Claude Code에서 구독을 별도로 사용하세요	Aboneliğinizi Claude Code içinde ayrıca kullanın
Google setup guide	Руководство по настройке Google	Guía de configuración de Google	Google 设置指南	Google 설정 가이드	Google kurulum kılavuzu
{count} of {total} enabled	Включено {count} из {total}	{count} de {total} habilitados	已启用 {count}/{total}	총 {total}개 중 {count}개 활성화	{total} seçenekten {count} tanesi etkin
Could not save model preference. Refresh and try again.	Не удалось сохранить выбор модели. Обновите и повторите попытку.	No se pudo guardar la preferencia del modelo. Actualiza e inténtalo de nuevo.	无法保存模型偏好。请刷新后重试。	모델 설정을 저장할 수 없습니다. 새로고침 후 다시 시도하세요.	Model tercihi kaydedilemedi. Yenileyip tekrar deneyin.
{percent}% used	Использовано {percent}%	{percent}% utilizado	已用 {percent}%	{percent}% 사용	%{percent} kullanıldı
This Task uses a retired connection method. Create a new Task and review its account and model.	В задаче используется устаревший способ подключения. Создайте новую задачу и проверьте аккаунт и модель.	Esta tarea usa un método de conexión retirado. Crea otra y revisa la cuenta y el modelo.	此任务使用已停用的连接方式。请新建任务并检查账号和模型。	이 작업은 지원이 종료된 연결 방식을 사용합니다. 새 작업을 만들고 계정과 모델을 확인하세요.	Bu görev kullanımdan kaldırılmış bir bağlantı yöntemi kullanıyor. Yeni görev oluşturup hesabı ve modeli inceleyin.
Local schedule expires	Конец локального расписания	Fin del horario local	本地计划到期	로컬 일정 만료	Yerel plan sonu
For scheduled AI, set expiry within 24 hours, 1–24 total runs and no spending. Leave blank for a manual draft.	Для ИИ по расписанию задайте срок до 24 часов, 1–24 запуска и нулевые расходы. Для ручного черновика оставьте пустым.	Para programar IA, elige hasta 24 horas, entre 1 y 24 ejecuciones y gasto cero. Deja en blanco para un borrador manual.	定时 AI 须在 24 小时内到期，共运行 1–24 次，禁止付费。手动草稿请留空。	예약 AI는 24시간 이내, 총 1~24회, 비용 0으로 설정하세요. 수동 초안은 비워 두세요.	Planlı yapay zekâ için 24 saat içinde bitiş, toplam 1–24 çalıştırma ve sıfır harcama seçin. Elle çalıştırmak için boş bırakın.
Manage account	Управление аккаунтом	Gestionar cuenta	管理账户	계정 관리	Hesabı yönet
Request a new compile check	Заново проверить компиляцию	Volver a comprobar la compilación	重新检查编译	컴파일 다시 확인	Derlemeyi tekrar denetle
Compiled · save only	Скомпилировано · только сохранение	Compilado · solo guardar	已编译 · 仅保存	컴파일됨 · 저장만	Derlendi · yalnızca kaydet
Proposed FasedScript	Предложенный FasedScript	FasedScript propuesto	建议的 FasedScript	제안된 FasedScript	Önerilen FasedScript
Reject original and review edits in Chat	Отклонить исходный вариант и проверить правки в чате	Rechazar el original y revisar cambios en el chat	拒绝原稿并在聊天中审核修改	원본 거절 후 채팅에서 수정 검토	Aslını reddet ve düzenlemeleri sohbette incele
Restore previous catalog	Восстановить прежний каталог	Recuperar catálogo anterior	恢复之前的目录	이전 카탈로그 복원	Önceki kataloğu geri yükle
Task AI	ИИ задачи	IA de tarea	任务 AI	작업 AI	Görev yapay zekâsı
Abstained	Нет вывода	Sin conclusión	未作判断	판단 보류	Karar verilmedi
Research only	Только исследование	Solo investigación	仅研究	연구 전용	Yalnızca araştırma
Alternative	Альтернатива	Alternativa	替代方案	대안	Alternatif
Uncertainty	Неопределённость	Incertidumbre	不确定性	불확실성	Belirsizlik
confidence	уверенность	confianza	置信度	신뢰도	güven
Valid until	Действует до	Válido hasta	有效期至	유효 기한	Geçerlilik sonu
Scheduled World Intel read via MCP	Чтение World Intel по расписанию через MCP	Lectura programada de World Intel por MCP	通过 MCP 定时读取 World Intel	MCP로 World Intel 예약 읽기	MCP ile planlı World Intel okuması
One local read per scheduled run. Up to five headlines from the past hour with urgency of at least 60%. Manual drafts use the local snapshot.	Одно локальное чтение за запуск по расписанию. До пяти заголовков за час со срочностью от 60%. Ручные черновики используют локальный снимок.	Una lectura local por ejecución programada. Hasta cinco titulares de la última hora con urgencia del 60% o más. Los borradores manuales usan la copia local.	每次计划运行本地读取一次。最多五条最近一小时内紧急度至少 60% 的标题。手动草稿使用本地快照。	예약 실행마다 로컬 읽기 한 번. 최근 한 시간 동안 긴급도 60% 이상인 제목 최대 5개. 수동 초안은 로컬 스냅샷을 사용합니다.	Planlı çalıştırma başına bir yerel okuma. Son saatte aciliyeti en az %60 olan en fazla beş başlık. Elle çalıştırılan taslaklar yerel anlık görüntüyü kullanır.
Local research. Connect News or closed-bar FasedScript and select a local model. Run a draft now or review a schedule under Execution & Limits. No actions or notifications.	Локальное исследование. Подключите новости или FasedScript по закрытым свечам и выберите локальную модель. Запустите черновик или проверьте расписание в настройках выполнения и лимитов. Без действий и уведомлений.	Investigación local. Conecta Noticias o FasedScript con velas cerradas y elige un modelo local. Ejecuta un borrador o revisa el horario en Ejecución y límites. Sin acciones ni avisos.	本地研究。连接新闻或收盘 K 线 FasedScript 并选择本地模型。立即运行草稿或在执行与限制中查看计划。无操作或通知。	로컬 연구. 뉴스 또는 마감 봉 FasedScript를 연결하고 로컬 모델을 선택하세요. 초안을 실행하거나 실행 및 제한에서 일정을 검토하세요. 작업과 알림은 없습니다.	Yerel araştırma. Haberler veya kapanmış mumlarla FasedScript bağlayıp yerel model seçin. Taslağı çalıştırın ya da Çalıştırma ve Sınırlar bölümünde planı inceleyin. İşlem ve bildirim yok.
Include bars	Включить свечи	Incluir velas	包含 K 线	봉 포함	Mumları ekle
Choose reply model	Выберите модель ответа	Elegir modelo de respuesta	选择回复模型	응답 모델 선택	Yanıt modelini seç
Choose account	Выберите аккаунт	Elegir cuenta	选择账户	계정 선택	Hesap seç
Preview selected chart data	Проверить выбранные данные графика	Ver datos seleccionados del gráfico	预览所选图表数据	선택한 차트 데이터 미리 보기	Seçili grafik verilerini önizle
Challenge my trade. Cite opposing evidence from the selected bars, identify a price or condition that invalidates the thesis, and flag missing evidence. Do not place orders.	Оспорь мою сделку. Приведи контраргументы по выбранным свечам, назови цену или условие отмены гипотезы и укажи, каких данных не хватает. Не выставляй ордера.	Cuestiona mi operación. Cita pruebas en contra de las velas seleccionadas, indica un precio o condición que invalide la tesis y señala qué datos faltan. No envíes órdenes.	质疑我的交易。引用所选 K 线中的反证，指出使假设失效的价格或条件以及缺失的证据。不要下单。	거래에 반론을 제시하세요. 선택한 봉에서 반대 근거를 인용하고 가설을 무효화할 가격이나 조건과 부족한 근거를 알려주세요. 주문하지 마세요.	İşlemimi sorgula. Seçili mumlardan karşı kanıt göster, tezi geçersiz kılan fiyatı veya koşulu ve eksik kanıtları belirt. Emir verme.
Challenge my trade	Оспорить сделку	Cuestionar mi operación	质疑我的交易	거래 반론 검토	İşlemimi sorgula
Schedule this prompt	Запланировать запрос	Programar esta consulta	定时运行此提示	이 프롬프트 예약	Bu istemi planla
Inactive draft saved. Edit and approve separately in Tasks.	Неактивный черновик сохранён. Измените и подтвердите отдельно в задачах.	Borrador inactivo guardado. Edita y aprueba aparte en Tareas.	已保存未启用草稿。请在任务中单独编辑并批准。	비활성 초안을 저장했습니다. 작업에서 별도로 편집하고 승인하세요.	Etkin olmayan taslak kaydedildi. Görevlerde ayrı olarak düzenleyin ve onaylayın.
Research prompt	Запрос исследования	Consulta de investigación	研究提示	연구 프롬프트	Araştırma istemi
Only this prompt and recent News headlines will go to the selected local model. No chat history, chart, tools or trading access.	Выбранная локальная модель получит только запрос и свежие заголовки. Без истории чата, графика, инструментов и доступа к торговле.	El modelo local solo recibe la consulta y titulares recientes. Sin historial, gráfico, herramientas ni acceso a operaciones.	所选本地模型仅接收此提示和最近的新闻标题。不含聊天记录、图表、工具或交易权限。	선택한 로컬 모델에 이 프롬프트와 최근 뉴스 제목만 전송합니다. 대화 기록, 차트, 도구 및 거래 권한은 제외됩니다.	Seçilen yerel model yalnız bu istemi ve son haber başlıklarını alır. Sohbet geçmişi, grafik, araç veya işlem yetkisi verilmez.
Choose local account	Выберите локальный аккаунт	Elegir cuenta local	选择本地账户	로컬 계정 선택	Yerel hesap seç
Interval in minutes	Интервал в минутах	Intervalo en minutos	间隔分钟数	간격(분)	Dakika cinsinden aralık
Draft report on this instance · 6 runs maximum · expires in 24 hours · no paid inference	Черновик отчёта здесь · до 6 запусков · срок 24 часа · без платных вызовов	Informe local · máximo 6 ejecuciones · caduca en 24 horas · sin inferencia de pago	本机报告草稿 · 最多 6 次 · 24 小时后到期 · 无付费推理	이 인스턴스의 보고서 초안 · 최대 6회 · 24시간 후 만료 · 유료 추론 없음	Bu sunucuda rapor taslağı · en fazla 6 çalıştırma · 24 saat · ücretli çıkarım yok
Save inactive draft	Сохранить неактивный черновик	Guardar borrador inactivo	保存未启用草稿	비활성 초안 저장	Etkin olmayan taslağı kaydet
Chat untested	Чат не проверен	Chat sin probar	聊天未测试	채팅 미확인	Sohbet denenmedi
Test Chat	Проверить чат	Probar chat	测试聊天	채팅 테스트	Sohbeti dene
No MCP tools granted for this test. Send only a ping to OpenAI.	Без доступа к инструментам MCP. Отправить только ping в OpenAI.	Sin herramientas MCP. Enviar solo un ping a OpenAI.	测试未授权 MCP 工具。只向 OpenAI 发送 ping。	MCP 도구 권한 없이 OpenAI에 ping만 보냅니다.	MCP araçlarına izin verilmez. OpenAI'a yalnızca ping gönderin.
Subscription expiry unavailable. Tasks blocked and untested. Fast, background and deep review require separate approval.	Срок подписки неизвестен. Задачи заблокированы и не проверены. Быстрый и фоновый режимы и глубокая проверка требуют отдельного разрешения.	Vencimiento desconocido. Tareas bloqueadas y sin probar. El modo rápido, el segundo plano y la revisión profunda requieren autorización aparte.	订阅到期时间未知。任务已禁用且未测试。快速、后台和深入审查需单独授权。	구독 만료일 미제공. 작업은 차단되어 테스트하지 않았습니다. 빠른 처리, 백그라운드 및 심층 검토에는 별도 승인이 필요합니다.	Abonelik süresi bilinmiyor. Görevler kapalı ve denenmedi. Hızlı işlem, arka plan ve derin inceleme ayrı onay ister.
Quota used and reset time	Использование квоты и время сброса	Cuota usada y hora de reinicio	配额用量和重置时间	할당량 사용률 및 초기화 시간	Kullanılan kota ve sıfırlama zamanı
Model list valid until	Список моделей действителен до	Lista de modelos válida hasta	模型列表有效期至	모델 목록 유효 기한	Model listesinin geçerlilik sonu
Permissions → Data	Разрешения → Данные	Permisos → Datos	权限 → 数据	권한 → 데이터	İzinler → Veriler
Chat test failed	Ошибка проверки чата	Falló la prueba de chat	聊天测试失败	채팅 테스트 실패	Sohbet testi başarısız
Chat verified	Чат проверен	Chat verificado	聊天已验证	채팅 확인됨	Sohbet doğrulandı
Sign in with another ChatGPT account	Войти с другой учётной записью ChatGPT	Entrar con otra cuenta de ChatGPT	使用其他 ChatGPT 账户登录	다른 ChatGPT 계정으로 로그인	Başka bir ChatGPT hesabıyla giriş yap
Device approval deadline	Срок подтверждения устройства	Límite para autorizar el dispositivo	设备授权截止时间	기기 승인 기한	Cihaz onay süresi
Interactive only. Unattended Tasks require a local model or an authorized API key.	Только для интерактивной работы. Автономные задачи требуют локальной модели или разрешённого ключа API.	Solo para uso interactivo. Las tareas desatendidas requieren un modelo local o una clave API autorizada.	仅限交互使用。无人值守任务需要本地模型或已授权的 API 密钥。	대화형 전용입니다. 무인 작업에는 로컬 모델이나 승인된 API 키가 필요합니다.	Yalnız etkileşimli kullanım içindir. Gözetimsiz görevler için yerel model veya yetkili API anahtarı gerekir.
Refresh to check this account. Choose a ready model in Chat under Reply model.	Обновите данные для проверки учётной записи. В чате выберите доступную модель в разделе «Модель ответа».	Actualiza para revisar esta cuenta. En Chat, elige una opción disponible en Modelo de respuesta.	刷新以检查此账户。在聊天的回复模型中选择可用模型。	새로 고침하여 계정을 확인하세요. 채팅의 응답 모델에서 사용 가능한 모델을 선택하세요.	Hesabı kontrol etmek için yenileyin. Sohbette Yanıt modeli altında hazır bir model seçin.
Refresh to verify Chat models.	Обновите список для проверки моделей чата.	Actualiza para verificar los modelos de chat.	刷新以验证聊天模型。	새로 고침하여 채팅 모델을 확인하세요.	Sohbet modellerini doğrulamak için yenileyin.
Verified Chat models	Проверенные модели чата	Modelos de chat verificados	已验证的聊天模型	확인된 채팅 모델	Doğrulanmış sohbet modelleri
Remote server	Удалённый сервер	Servidor remoto	远程服务器	원격 서버	Uzak sunucu
This computer	Этот компьютер	Este equipo	此计算机	이 컴퓨터	Bu bilgisayar
Install OpenAI Codex 0.180.0 (Apache-2.0) under ~/.fased/tools for the host user running Fased. Fased verifies the GitHub download before opening device sign-in. No npm or administrator access required.	Установить OpenAI Codex 0.180.0 (Apache-2.0) в ~/.fased/tools для пользователя Fased на этом узле. Fased проверит загрузку с GitHub до входа по коду. npm и права администратора не нужны.	Instala OpenAI Codex 0.180.0 (Apache-2.0) en ~/.fased/tools para el usuario que ejecuta Fased. Fased verifica la descarga de GitHub antes del acceso por código. No necesitas npm ni permisos de administrador.	为运行 Fased 的主机用户在 ~/.fased/tools 中安装 OpenAI Codex 0.180.0 (Apache-2.0)。Fased 在设备登录前验证 GitHub 下载。无需 npm 或管理员权限。	Fased 실행 계정의 ~/.fased/tools에 OpenAI Codex 0.180.0 (Apache-2.0)을 설치합니다. 기기 로그인 전 GitHub 다운로드를 검증합니다. npm과 관리자 권한은 필요 없습니다.	OpenAI Codex 0.180.0 (Apache-2.0) Fased'i çalıştıran kullanıcı için ~/.fased/tools altına kurulur. Fased cihazla girişten önce GitHub indirmesini doğrular. npm veya yönetici yetkisi gerekmez.
Fased manages this installation.	Установкой управляет Fased.	Fased gestiona esta instalación.	此安装由 Fased 管理。	Fased가 이 설치를 관리합니다.	Bu kurulumu Fased yönetir.
Use the existing installation on this host.	Используйте имеющуюся установку на этом узле.	Usa la instalación existente en este equipo.	使用此主机上已有的安装。	이 호스트의 기존 설치를 사용하세요.	Bu makinedeki mevcut kurulumu kullanın.
Device approval opens at auth.openai.com. Login stays in the execution account’s Codex home. Chat can send your prompt, selected context and tool results to OpenAI. No sample is sent during setup.	Подтвердите устройство на auth.openai.com. Вход хранится в каталоге Codex учётной записи запуска. Чат может отправлять запрос, выбранный контекст и результаты инструментов в OpenAI. При настройке примеры не передаются.	Autoriza el dispositivo en auth.openai.com. La sesión se guarda en el directorio de Codex de la cuenta de ejecución. El chat puede enviar a OpenAI tu consulta, el contexto elegido y resultados de herramientas. La configuración no envía muestras.	在 auth.openai.com 授权设备。登录信息保存在运行账户的 Codex 目录中。聊天可能向 OpenAI 发送提示、所选上下文和工具结果。设置期间不发送示例。	auth.openai.com에서 기기를 승인하세요. 로그인은 실행 계정의 Codex 홈에 저장됩니다. 채팅은 요청, 선택한 문맥과 도구 결과를 OpenAI에 보낼 수 있습니다. 설정 중 예제는 전송하지 않습니다.	Cihazı auth.openai.com üzerinden onaylayın. Oturum çalıştıran hesabın Codex dizininde kalır. Sohbet isteminizi, seçilen bağlamı ve araç sonuçlarını OpenAI'a gönderebilir. Kurulum sırasında örnek gönderilmez.
Signed in. Check the model list before using Chat.	Вход выполнен. Перед чатом проверьте список моделей.	Sesión iniciada. Revisa los modelos antes de chatear.	已登录。聊天前请检查模型列表。	로그인했습니다. 채팅 전에 모델 목록을 확인하세요.	Giriş yapıldı. Sohbetten önce model listesini kontrol edin.
Chat requires a verified ChatGPT login.	Для чата подтвердите вход в ChatGPT.	El chat requiere un inicio de sesión verificado en ChatGPT.	聊天需要已验证的 ChatGPT 登录。	채팅하려면 ChatGPT 로그인을 확인해야 합니다.	Sohbet için doğrulanmış ChatGPT oturumu gerekir.
Chat test, quota and expiry unknown. Tasks blocked. Fast/background and deep review need separate approval.	Результат проверки чата, квота и срок неизвестны. Задачи заблокированы. Быстрый, фоновый режимы и глубокий анализ требуют отдельного разрешения.	Prueba de chat, cuota y caducidad desconocidas. Tareas bloqueadas. El modo rápido, el segundo plano y el análisis profundo requieren aprobación aparte.	聊天测试结果、配额和到期时间未知。任务已禁用。快速、后台和深入审查需要单独批准。	채팅 테스트, 할당량과 만료일은 알 수 없습니다. 작업은 차단되었습니다. 빠른 처리, 백그라운드 및 심층 검토에는 별도 승인이 필요합니다.	Sohbet testi, kota ve süre bilinmiyor. Görevler kapalı. Hızlı işlem, arka plan ve derin inceleme ayrı onay ister.
Automatic installation and device sign-in are unavailable for this runtime.	Для этой среды недоступны автоматическая установка и вход по коду.	Este entorno no admite instalación automática ni acceso por código de dispositivo.	此环境不支持自动安装和设备登录。	이 환경에서는 자동 설치와 기기 로그인을 사용할 수 없습니다.	Bu ortamda otomatik kurulum ve cihazla giriş kullanılamaz.
Advanced manual setup	Ручная настройка	Configuración manual avanzada	高级手动设置	고급 수동 설정	Gelişmiş elle kurulum
Install and sign in on the host running Fased. Enter the absolute executable path and a separate Codex home for this account. Never enter a token.	Установите Codex и войдите на узле Fased. Укажите абсолютный путь к программе и отдельный каталог Codex для этой учётной записи. Не вводите токен.	Instala e inicia sesión donde se ejecuta Fased. Indica la ruta absoluta del ejecutable y un directorio Codex propio para esta cuenta. Nunca introduzcas un token.	在运行 Fased 的主机上安装并登录。输入可执行文件绝对路径和此账户独立的 Codex 目录。切勿输入令牌。	Fased 실행 호스트에 설치하고 로그인하세요. 실행 파일의 절대 경로와 별도 계정용 Codex 홈을 입력하세요. 토큰을 입력하지 마세요.	Fased'in çalıştığı makinede kurup giriş yapın. Tam çalıştırılabilir dosya yolunu ve bu hesaba özel Codex dizinini girin. Erişim belirteci girmeyin.
Repair and sign in	Восстановить и войти	Reparar e iniciar sesión	修复并登录	복구 후 로그인	Onar ve giriş yap
Install and sign in	Установить и войти	Instalar e iniciar sesión	安装并登录	설치 후 로그인	Kur ve giriş yap
Sign in with device code	Войти по коду устройства	Acceder con código de dispositivo	使用设备代码登录	기기 코드로 로그인	Cihaz koduyla giriş yap
Use existing installation	Использовать имеющуюся установку	Usar instalación existente	使用已有安装	기존 설치 사용	Mevcut kurulumu kullan
Browser address unavailable	Адрес для браузера недоступен	Dirección del navegador no disponible	浏览器地址不可用	브라우저 주소를 사용할 수 없습니다	Tarayıcı adresi kullanılamıyor
Data location	Расположение данных	Ubicación de datos	数据位置	데이터 위치	Veri konumu
Check signer status in Settings → System. A locked signer cannot sign.	Проверьте состояние подписанта в Настройки → Система. Заблокированный подписант не может подписывать.	Comprueba el firmante en Ajustes → Sistema. Un firmante bloqueado no puede firmar.	在设置 → 系统中检查签名器状态。锁定时无法签名。	설정 → 시스템에서 서명기 상태를 확인하세요. 잠긴 서명기는 서명할 수 없습니다.	Ayarlar → Sistem bölümünde imzalayıcıyı kontrol edin. Kilitliyken imzalayamaz.
Trust only personal devices. A new browser on an enrolled Tailscale device can reconnect. Manage access in Settings → Security → Devices.	Доверяйте только личным устройствам. Новый браузер на зарегистрированном устройстве Tailscale может подключиться снова. Управление доступом в Настройки → Безопасность → Устройства.	Confía solo en dispositivos personales. Un navegador nuevo en un dispositivo Tailscale registrado puede reconectarse. Gestiona el acceso en Ajustes → Seguridad → Dispositivos.	仅信任个人设备。已注册的 Tailscale 设备上的新浏览器可以重新连接。在设置 → 安全 → 设备中管理访问。	개인 기기만 신뢰하세요. 등록된 Tailscale 기기의 새 브라우저는 다시 연결할 수 있습니다. 설정 → 보안 → 기기에서 접근을 관리하세요.	Yalnız kişisel cihazlara güvenin. Kayıtlı Tailscale cihazında yeni tarayıcı tekrar bağlanabilir. Erişimi Ayarlar → Güvenlik → Cihazlar bölümünden yönetin.
Private one-time link. Only open it on your own device. It hides after one minute. Hiding does not revoke it.	Личная одноразовая ссылка. Открывайте только на своём устройстве. Через минуту ссылка скроется, но останется действительной.	Enlace privado de un solo uso. Ábrelo solo en tu dispositivo. Se oculta al minuto sin revocarse.	私密一次性链接。仅在自己的设备上打开。一分钟后隐藏，隐藏不会撤销链接。	개인 일회용 링크입니다. 본인 기기에서만 여세요. 1분 후 숨겨지지만 취소되지는 않습니다.	Özel tek kullanımlık bağlantıyı yalnız kendi cihazınızda açın. Bir dakika sonra gizlenir. Gizlemek iptal etmez.
Valid for 3 minutes.	Действует 3 минуты.	Válido durante 3 minutos.	有效期为 3 分钟。	3분간 유효합니다.	3 dakika geçerli.
Valid for 15 minutes.	Действует 15 минут.	Válido durante 15 minutos.	有效期为 15 分钟。	15분간 유효합니다.	15 dakika geçerli.
Select and copy the link manually.	Выделите и скопируйте ссылку вручную.	Selecciona y copia el enlace manualmente.	请手动选择并复制链接。	링크를 직접 선택하고 복사하세요.	Bağlantıyı elle seçip kopyalayın.
Hide link	Скрыть ссылку	Ocultar enlace	隐藏链接	링크 숨기기	Bağlantıyı gizle
For unattended Tasks, select a local model or an authorized API key and model. Chat sign-ins and CLI subscriptions are interactive only.	Для автономных задач выберите локальную модель или разрешённый API-ключ и модель. Вход через чат и подписки CLI доступны только в интерактивном режиме.	Para tareas desatendidas, elige un modelo local o una clave API autorizada y un modelo. Las sesiones de chat y las suscripciones CLI son solo para uso interactivo.	无人值守任务请选择本地模型或已授权的 API 密钥和模型。聊天登录和 CLI 订阅仅限交互使用。	무인 작업에는 로컬 모델 또는 승인된 API 키와 모델을 선택하세요. 채팅 로그인과 CLI 구독은 대화형으로만 사용할 수 있습니다.	Gözetimsiz görevler için yerel model veya yetkili API anahtarı ve model seçin. Sohbet girişleri ve CLI abonelikleri yalnızca etkileşimli kullanım içindir.
Open the link and enter the code only on the provider’s page. Enable device code login in ChatGPT security settings if prompted, then return here.	Откройте ссылку и введите код только на сайте провайдера. При необходимости включите вход по коду устройства в настройках безопасности ChatGPT и вернитесь сюда.	Abre el enlace e introduce el código solo en la página del proveedor. Si se solicita, activa el acceso con código de dispositivo en la seguridad de ChatGPT y vuelve aquí.	打开链接，仅在服务商页面输入代码。如有提示，请在 ChatGPT 安全设置中启用设备代码登录，然后返回此处。	링크를 열고 제공업체 페이지에서만 코드를 입력하세요. 안내가 표시되면 ChatGPT 보안 설정에서 기기 코드 로그인을 켜고 돌아오세요.	Bağlantıyı açıp kodu yalnızca sağlayıcının sayfasına girin. İstenirse ChatGPT güvenlik ayarlarında cihaz koduyla girişi etkinleştirin ve buraya dönün.
budget	бюджет	de presupuesto	预算	예산	bütçe
Note	Заметка	Nota	备注	메모	Not
Sun	Вс	Dom	周日	일	Paz
Mon	Пн	Lun	周一	월	Pzt
Tue	Вт	Mar	周二	화	Sal
Wed	Ср	Mié	周三	수	Çar
Thu	Чт	Jue	周四	목	Per
Fri	Пт	Vie	周五	금	Cum
Sat	Сб	Sáb	周六	토	Cmt
Choose at least one day.	Выберите хотя бы один день.	Elige al menos un día.	请至少选择一天。	하루 이상 선택하세요.	En az bir gün seçin.
Show in inbox	Показывать во входящих	Mostrar en la bandeja	在收件箱显示	받은 알림에 표시	Gelen kutusunda göster
Update mode	Режим обновлений	Modo de actualización	更新模式	업데이트 모드	Güncelleme modu
Automatic	Автоматически	Automático	自动	자동	Otomatik
Automatic installation is not active.	Автоматическая установка отключена.	La instalación automática está desactivada.	自动安装尚未启用。	자동 설치가 활성화되지 않았습니다.	Otomatik kurulum aktif değil.
Automatic updates active	Автоматические обновления активны	Actualizaciones automáticas activas	自动更新已启用	자동 업데이트 활성	Otomatik güncellemeler aktif
Update now	Обновить сейчас	Actualizar ahora	立即更新	지금 업데이트	Şimdi güncelle
Updating…	Обновление…	Actualizando…	正在更新…	업데이트 중…	Güncelleniyor…
Restarting Fased…	Перезапуск Fased…	Reiniciando Fased…	正在重启 Fased…	Fased 재시작 중…	Fased yeniden başlatılıyor…
Could not start update.	Не удалось запустить обновление.	No se pudo iniciar la actualización.	无法启动更新。	업데이트를 시작할 수 없습니다.	Güncelleme başlatılamadı.
Restart timed out. Refresh the page.	Превышено время перезапуска. Обновите страницу.	Se agotó el tiempo de reinicio. Recarga la página.	重启超时，请刷新页面。	재시작 시간이 초과되었습니다. 페이지를 새로고침하세요.	Yeniden başlatma zaman aşımına uğradı. Sayfayı yenileyin.
Schedule and version	Расписание и версия	Horario y versión	时间与版本	일정 및 버전	Program ve sürüm
Connect and sign in to view updates.	Подключитесь и войдите для просмотра обновлений.	Conéctate e inicia sesión para ver las actualizaciones.	连接并登录以查看更新。	업데이트를 보려면 연결 후 로그인하세요.	Güncellemeleri görmek için bağlanın ve oturum açın.
Version pinned	Версия закреплена	Versión fijada	版本已固定	버전 고정됨	Sürüm sabitlendi
Unpin	Открепить	Desfijar	取消固定	고정 해제	Sabitlemeyi kaldır
Update available	Доступно обновление	Actualización disponible	有可用更新	업데이트 가능	Güncelleme mevcut
Up to date	Актуальная версия	Actualizado	已是最新版本	최신 상태	Güncel
Update status unavailable. Refresh and try again.	Статус недоступен. Обновите и повторите.	Estado no disponible. Actualiza e inténtalo de nuevo.	更新状态不可用。请刷新后重试。	업데이트 상태를 확인할 수 없습니다. 새로 고침 후 다시 시도하세요.	Güncelleme durumu alınamıyor. Yenileyip tekrar deneyin.
Paused	Пауза	En pausa	已暂停	일시 중지	Duraklatıldı
Scheduled	Запланировано	Programada	已计划	예약됨	Planlı
Held	Нужна проверка	Requiere revisión	待审核	검토 필요	Bekletildi
Strategy name	Название стратегии	Nombre de estrategia	策略名称	전략 이름	Strateji adı
Observed	Получено	Observado	观测时间	관측 시각	Gözlendi
Add wallet	Добавить кошелёк	Añadir cartera	添加钱包	지갑 추가	Cüzdan ekle
Wallet name	Название кошелька	Nombre de cartera	钱包名称	지갑 이름	Cüzdan adı
No wallets	Нет кошельков	Sin carteras	暂无钱包	지갑 없음	Cüzdan yok
No wallet	Нет кошелька	Sin cartera	暂无钱包	지갑 없음	Cüzdan yok
Watch	Наблюдать	Observar	观察	조회	İzle
Create	Создать	Crear	创建	생성	Oluştur
Import	Импорт	Importar	导入	가져오기	İçe aktar
Attach	Подключить	Vincular	关联	연결	Bağla
Check	Проверить	Comprobar	检查	확인	Kontrol et
Manual	Вручную	Manual	手动	수동	Manuel
Devnet	Тестовая сеть	Red de pruebas	测试网	테스트넷	Devnet
Mainnet	Основная сеть	Red principal	主网	메인넷	Mainnet
Type	Тип	Tipo	类型	유형	Tür
Analysis	Анализ	Análisis	分析	분석	Analiz
Analyze	Анализировать	Analizar	分析	분석하기	Analiz et
Prompt	Запрос	Instrucción	提示词	요청	İstem
Context	Контекст	Contexto	上下文	맥락	Bağlam
Optional	Необязательный	Opcional	可选	선택	İsteğe bağlı
Required	Обязательный	Obligatorio	必需	필수	Gerekli
Running	Выполняется	En ejecución	运行中	실행 중	Çalışıyor
Reason	Причина	Motivo	原因	이유	Neden
Advanced	Дополнительно	Avanzado	高级	고급	Gelişmiş
tokens	токенов	tokens	令牌	토큰	token
Add provider	Добавить провайдера	Añadir proveedor	添加提供商	공급자 추가	Sağlayıcı ekle
Models unavailable	Модели недоступны	Modelos no disponibles	模型不可用	모델을 사용할 수 없습니다	Modeller kullanılamıyor
Recommended	Рекомендуемые	Recomendados	推荐	추천	Önerilen
All models	Все модели	Todos los modelos	全部模型	모든 모델	Tüm modeller
Refresh models	Обновить модели	Actualizar modelos	刷新模型	모델 새로고침	Modelleri yenile
15 minutes	15 минут	15 minutos	15 分钟	15분	15 dakika
1 hour	1 час	1 hora	1 小时	1시간	1 saat
Expired	Истекло	Caducado	已过期	만료됨	Süresi doldu
Unlocked	Разблокировано	Desbloqueado	已解锁	잠금 해제됨	Kilidi açık
OpenAI fixture	Тест OpenAI	Prueba OpenAI	OpenAI 测试	OpenAI 테스트	OpenAI test
Saved strategies	Сохранённые стратегии	Estrategias guardadas	已保存策略	저장된 전략	Kayıtlı stratejiler
BTC / USD	BTC / USD	BTC / USD	BTC / USD	BTC / USD	BTC / USD
No update hold observed	Приостановка обновления не обнаружена	No se observa bloqueo de actualización	未发现更新暂停	업데이트 보류 없음	Güncelleme bekletmesi yok
Signer not configured	Подписант не настроен	Firmante sin configurar	签名器未配置	서명기 미설정	İmzalayıcı yapılandırılmadı
Metadata paused	Метаданные приостановлены	Metadatos en pausa	元数据已暂停	메타데이터 일시 중지	Meta veri duraklatıldı
Signer hold reported	Подписант сообщает о приостановке	Bloqueo del firmante comunicado	签名器报告暂停	서명기 보류 보고됨	İmzalayıcı bekletmesi bildirildi
Recovery review required	Нужна проверка восстановления	Requiere revisión de recuperación	需要恢复审核	복구 검토 필요	Kurtarma incelemesi gerekli
Status incomplete	Неполное состояние	Estado incompleto	状态不完整	상태 정보 불완전	Durum eksik
Locked	Заблокировано	Bloqueado	已锁定	잠김	Kilitli
Reported	Сообщается	Comunicado	已报告	보고됨	Bildirildi
Not reported	Не сообщается	No comunicado	未报告	보고되지 않음	Bildirilmedi
Unknown	Неизвестно	Desconocido	未知	알 수 없음	Bilinmiyor
Bots	Боты	Bots	机器人	봇	Botlar
scheduled	запланировано	programado	已计划	예약됨	planlandı
paused	на паузе	en pausa	已暂停	일시 중지됨	duraklatıldı
held	приостановлено	retenido	已保留	보류됨	bekletildi
completed	завершено	completado	已完成	완료됨	tamamlandı
cancelled	отменено	cancelado	已取消	취소됨	iptal edildi
running	выполняется	en ejecución	运行中	실행 중	çalışıyor
failed	ошибка	fallido	失败	실패	başarısız
prepared	подготовлено	preparado	已准备	준비됨	hazırlandı
queued	в очереди	en cola	排队中	대기 중	kuyrukta
unknown	неизвестно	desconocido	未知	알 수 없음	bilinmiyor
approved	утверждено	aprobado	已批准	승인됨	onaylandı
pending	ожидание	pendiente	待处理	대기 중	bekliyor
revoked	отозвано	revocado	已撤销	철회됨	iptal edildi
expired	истекло	caducado	已过期	만료됨	süresi doldu
draft	черновик	borrador	草稿	초안	taslak
. Refresh to check again.	. Обновите для проверки.	. Actualiza para comprobarlo.	。刷新以重新检查。	. 새로고침하여 확인하세요.	. Tekrar kontrol etmek için yenileyin.
AI connection	Подключение ИИ	Conexión de IA	AI 连接	AI 연결	YZ bağlantısı
Account	Аккаунт	Cuenta	账户	계정	Hesap
Actions	Действия	Acciones	操作	작업	Eylemler
Address	Адрес	Dirección	地址	주소	Adres
Agent chat workspace	Рабочая область чата	Espacio de chat del agente	智能体聊天工作区	에이전트 채팅 작업 공간	Ajan sohbet çalışma alanı
App-owned metadata; verify in the owner terminal.	Метаданные приложения; проверяйте в терминале владельца.	Metadatos de la aplicación; verifica en el terminal del propietario.	应用元数据；请在所有者终端验证。	앱 소유 메타데이터입니다. 소유자 터미널에서 확인하세요.	Uygulamaya ait meta veri; sahip terminalinde doğrulayın.
Back	Назад	Atrás	返回	뒤로	Geri
Bot	Бот	Bot	机器人	봇	Bot
Capital	Капитал	Capital	资金	자본	Sermaye
Checking…	Проверка…	Comprobando…	检查中…	확인 중…	Kontrol ediliyor…
Claim this workspace	Закрепить рабочую область	Reclamar este espacio	认领此工作区	작업 공간 소유권 설정	Bu çalışma alanını sahiplen
Claim workspace	Закрепить область	Reclamar espacio	认领工作区	작업 공간 등록	Çalışma alanını sahiplen
Close	Закрыть	Cerrar	关闭	닫기	Kapat
Connect	Подключить	Conectar	连接	연결	Bağlan
Connect to Fased	Подключиться к Fased	Conectar a Fased	连接 Fased	Fased에 연결	Fased'e bağlan
Connect to Remote	Подключиться к Remote	Conectar a instancia remota	连接远程实例	원격 인스턴스에 연결	Uzağa bağlan
Connecting to Fased…	Подключение к Fased…	Conectando a Fased…	正在连接 Fased…	Fased에 연결 중…	Fased'e bağlanılıyor…
Connection	Подключение	Conexión	连接	연결	Bağlantı
Workspace locked	Рабочая область заблокирована	Espacio de trabajo bloqueado	工作区已锁定	작업 공간 잠김	Çalışma alanı kilitlendi
Workspace locked. Server revocation pending. Reconnect to retry.	Рабочая область заблокирована. Сеанс на сервере ещё не отозван. Подключитесь снова, чтобы повторить попытку.	Espacio de trabajo bloqueado. La revocación en el servidor está pendiente. Vuelve a conectarte para reintentar.	工作区已锁定。服务器尚未确认撤销会话。请重新连接以重试。	작업 공간이 잠겼습니다. 서버의 세션 해제를 기다리는 중입니다. 다시 연결하여 재시도하세요.	Çalışma alanı kilitlendi. Sunucuda oturum iptali bekleniyor. Tekrar denemek için yeniden bağlanın.
Server revocation unconfirmed. Review active sessions after signing in.	Отзыв сеанса на сервере не подтверждён. После входа проверьте активные сеансы.	El servidor no ha confirmado la revocación. Revisa las sesiones activas al iniciar sesión.	服务器尚未确认撤销会话。请在登录后检查活动会话。	서버의 세션 해제를 확인하지 못했습니다. 로그인 후 활성 세션을 확인하세요.	Sunucuda oturum iptali doğrulanamadı. Giriş yaptıktan sonra etkin oturumları kontrol edin.
Connection unavailable	Подключение недоступно	Conexión no disponible	连接不可用	연결 불가	Bağlantı kullanılamıyor
Connection:	Подключение:	Conexión:	连接：	연결:	Bağlantı:
Continue	Продолжить	Continuar	继续	계속	Devam et
Continue to this instance	Открыть этот экземпляр	Continuar a esta instancia	继续前往此实例	이 인스턴스로 이동	Bu örneğe devam et
Conversations	Диалоги	Conversaciones	对话	대화	Sohbetler
Core intent reference	Ссылка на намерение приложения	Referencia de intención del núcleo	应用意图引用	앱 의도 참조	Core niyet referansı
Core metadata fence	Барьер метаданных	Barrera de metadatos	元数据屏障	메타데이터 보호 경계	Core meta veri sınırı
Create owner password	Задать пароль владельца	Crear contraseña del propietario	设置所有者密码	소유자 비밀번호 설정	Sahip şifresi oluştur
Current	Текущая	Actual	当前	현재	Mevcut
Days	Дни	Días	天	일	Gün
Desktop connection	Подключение с компьютера	Conexión de escritorio	桌面连接	데스크톱 연결	Masaüstü bağlantısı
Diagnostics	Диагностика	Diagnóstico	诊断	진단	Tanılama
Dismiss notification	Убрать уведомление	Descartar notificación	关闭通知	알림 닫기	Bildirimi kapat
Edit task	Изменить задачу	Editar tarea	编辑任务	작업 편집	Görevi düzenle
Edit:	Правка:	Editar:	编辑：	편집:	Düzenle:
Evaluate now	Оценить сейчас	Evaluar ahora	立即评估	지금 평가	Şimdi değerlendir
Every	Каждые	Cada	每隔	간격	Her
Execution	Исполнение	Ejecución	执行	실행	Yürütme
Expiry	Срок действия	Caducidad	有效期	유효 기간	Bitiş süresi
Fresh	Свежие	Reciente	新鲜	최신	Güncel
Hours	Часы	Horas	小时	시간	Saat
Instance	Экземпляр	Instancia	实例	인스턴스	Örnek
Instance URL	URL экземпляра	URL de la instancia	实例 URL	인스턴스 URL	Örnek URL
Instance details	Сведения об экземпляре	Detalles de la instancia	实例详情	인스턴스 세부 정보	Örnek detayları
Last observed:	Последнее наблюдение:	Última observación:	最近观测：	마지막 관측:	Son gözlem:
Limits:	Лимиты:	Límites:	限额：	한도:	Limitler:
Linux	Linux	Linux	Linux	Linux	Linux
Loading local agent records…	Загрузка записей агента…	Cargando registros del agente…	正在加载本地智能体记录…	로컬 에이전트 기록 불러오는 중…	Yerel ajan kayıtları yükleniyor…
Location	Расположение	Ubicación	位置	위치	Konum
Mark all read	Прочитать все	Marcar todo como leído	全部标为已读	모두 읽음으로 표시	Tümünü okundu işaretle
Mark read	Прочитано	Marcar como leído	标为已读	읽음으로 표시	Okundu işaretle
Message your agent	Сообщение агенту	Escribe a tu agente	给智能体发消息	에이전트에게 메시지 보내기	Ajanına mesaj yaz
Message your agent…	Напишите агенту…	Escribe a tu agente…	向智能体发送消息…	에이전트에게 메시지를 보내세요…	Ajanına mesaj yaz…
Minutes	Минуты	Minutos	分钟	분	Dakika
Model:	Модель:	Modelo:	模型：	모델:	Model:
No connection saved	Нет сохранённого подключения	Sin conexión guardada	未保存连接	저장된 연결 없음	Kayıtlı bağlantı yok
No matching conversations	Диалоги не найдены	Sin conversaciones coincidentes	未找到匹配对话	일치하는 대화 없음	Eşleşen sohbet yok
No matching conversations.	Диалоги не найдены.	No hay conversaciones coincidentes.	未找到匹配对话。	일치하는 대화가 없습니다.	Eşleşen sohbet yok.
None	Нет	Ninguno	无	없음	Yok
Notification inbox	Входящие уведомления	Bandeja de notificaciones	通知收件箱	알림 받은 편지함	Bildirim kutusu
Once	Однократно	Una vez	单次	한 번	Bir kez
Open Chat	Открыть чат	Abrir Chat	打开聊天	채팅 열기	Sohbeti aç
Open Tasks	Открыть задачи	Abrir tareas	打开任务	작업 열기	Görevleri aç
Opening your workspace	Открытие рабочей области	Abriendo tu espacio	正在打开工作区	작업 공간 여는 중	Çalışma alanınız açılıyor
Operation	Операция	Operación	操作	작업	İşlem
Owner inventory command	Команда инвентаризации владельца	Comando de inventario del propietario	所有者清单命令	소유자 인벤토리 명령	Sahip envanter komutu
Owner password	Пароль владельца	Contraseña del propietario	所有者密码	소유자 비밀번호	Sahip şifresi
Persona	Персона	Personalidad	角色设定	페르소나	Kişilik
Policy	Политика	Política	策略	정책	Politika
Previous connection unavailable	Прежнее подключение недоступно	Conexión anterior no disponible	原连接不可用	이전 연결을 사용할 수 없음	Önceki bağlantı kullanılamıyor
Profile	Профиль	Perfil	档案	프로필	Profil
Published	Опубликовано	Publicado	发布时间	게시 시각	Yayınlandı
Quantity	Количество	Cantidad	数量	수량	Miktar
READ	ПРОСМОТР	LECTURA	读取	읽기	OKUMA
READ ONLY	ТОЛЬКО ПРОСМОТР	SOLO LECTURA	只读	읽기 전용	SALT OKUNUR
Read	Читать	Leer	读取	읽기	Okundu
Reading update status…	Чтение состояния обновления…	Consultando estado de actualización…	正在读取更新状态…	업데이트 상태 읽는 중…	Güncelleme durumu okunuyor…
Record	Запись	Registro	记录	기록	Kayıt
Recorded	Записано	Registrado	已记录	기록됨	Kaydedildi
Recovery guidance	Помощь по восстановлению	Guía de recuperación	恢复指引	복구 안내	Kurtarma rehberi
Refresh	Обновить	Actualizar	刷新	새로고침	Yenile
Refresh records	Обновить записи	Actualizar registros	刷新记录	기록 새로고침	Kayıtları yenile
Refresh update status	Обновить состояние обновления	Actualizar estado de actualización	刷新更新状态	업데이트 상태 새로고침	Güncelleme durumunu yenile
Rename	Переименовать	Renombrar	重命名	이름 바꾸기	Yeniden adlandır
Request	Запрос	Solicitud	请求	요청	İstek
Results	Результаты	Resultados	结果	결과	Sonuçlar
Retained	Сохранено	Conservado	已保留	보관됨	Saklandı
Retry connection	Повторить подключение	Reintentar conexión	重试连接	연결 재시도	Bağlantıyı yeniden dene
Reuse	Использовать снова	Reutilizar	复用	재사용	Yeniden kullan
Review	Проверить	Revisar	审核	검토	İncele
Review digest:	Хеш проверки:	Resumen de revisión:	审核摘要：	검토 해시:	Özet inceleme:
Review setup	Проверить настройки	Revisar configuración	审核设置	설정 검토	Kurulumu gözden geçir
Review:	Проверка:	Revisión:	审核：	검토:	İnceleme:
Run	Запустить	Ejecutar	运行	실행	Çalıştır
Run once	Запустить один раз	Ejecutar una vez	运行一次	한 번 실행	Bir kez çalıştır
SHA-256:	SHA-256:	SHA-256:	SHA-256：	SHA-256:	SHA-256:
Saved deployment preference	Сохранённое размещение	Preferencia de despliegue guardada	已保存部署偏好	저장된 배포 설정	Kayıtlı dağıtım tercihi
Set up later	Настроить позже	Configurar más tarde	稍后设置	나중에 설정	Daha sonra kur
Sign in	Войти	Iniciar sesión	登录	로그인	Oturum aç
Signer connection	Подключение подписанта	Conexión del firmante	签名器连接	서명기 연결	İmzalayıcı bağlantısı
Signer recovery hold	Подписант ожидает восстановления	Recuperación del firmante pendiente	签名器恢复暂停	서명기 복구 보류	İmzalayıcı kurtarma bekletmesi
Signer update / storage hold	Подписант приостановлен для обновления/хранилища	Firmante detenido por actualización/almacenamiento	签名器更新/存储暂停	서명기 업데이트/저장소 보류	İmzalayıcı güncelleme / depolama bekletmesi
Task	Задача	Tarea	任务	작업	Görev
Task details	Сведения о задаче	Detalles de la tarea	任务详情	작업 세부 정보	Görev detayları
Task details unavailable	Сведения о задаче недоступны	Detalles de la tarea no disponibles	任务详情不可用	작업 세부 정보를 불러올 수 없습니다	Görev detayları kullanılamıyor
Task kind	Тип задачи	Tipo de tarea	任务类型	작업 종류	Görev türü
Task:	Задача:	Tarea:	任务：	작업:	Görev:
Unavailable model:	Недоступная модель:	Modelo no disponible:	模型不可用：	사용할 수 없는 모델:	Kullanılamayan model:
Unit	Единица	Unidad	单位	단위	Birim
Up to	До	Hasta	最多	최대	En fazla
Updates & recovery	Обновления и восстановление	Actualizaciones y recuperación	更新与恢复	업데이트 및 복구	Güncellemeler ve kurtarma
Vault passphrase	Парольная фраза хранилища	Frase de acceso del almacén	保险库口令	보관함 암호	Kasa parolası
Version	Версия	Versión	版本	버전	Sürüm
WEN Operator	WEN Operator	WEN Operator	WEN Operator	WEN Operator	WEN Operatörü
Wallet	Кошелёк	Cartera	钱包	지갑	Cüzdan
Wallet lock	Блокировка кошелька	Bloqueo de cartera	钱包锁定	지갑 잠금	Cüzdan kilidi
Wallet mode	Режим кошелька	Modo de cartera	钱包模式	지갑 모드	Cüzdan modu
Windows	Windows	Windows	Windows	Windows	Windows
Workspace	Рабочая область	Espacio de trabajo	工作区	작업 공간	Çalışma alanı
You	Вы	Tú	您	사용자	Sen
bytes	байт	bytes	字节	바이트	bayt
cap.	лимита.	del límite.	上限。	한도.	limit
e.g. Portfolio Researcher	Например: Исследователь портфеля	P. ej., Analista de cartera	例如：投资组合研究员	예: 포트폴리오 연구원	örn. Portföy Araştırmacısı
locked	заблокировано	bloqueado	已锁定	잠김	kilitli
macOS	macOS	macOS	macOS	macOS	macOS
no	нет	no	否	아니요	hayır
ready	готово	listo	就绪	준비됨	hazır
s	с	s	秒	초	sn
s ·	с ·	s ·	秒 ·	초 ·	sn ·
unverified	не проверено	sin verificar	未验证	미검증	doğrulanmadı
v	вер.	v	版本	버전	s
yes	да	sí	是	예	evet
· v	· вер.	· v	· 版本	· 버전	· s
1 rule recalled	Учтено 1 правило	1 regla recordada	已调用 1 条规则	규칙 1개 반영됨	1 kural hatırlandı
Add rule	Добавить правило	Añadir regla	添加规则	규칙 추가	Kural ekle
Always active	Всегда активно	Siempre activa	始终启用	항상 활성	Her zaman aktif
Ask in Chat	Спросить в чате	Preguntar en el chat	在对话中询问	채팅에서 묻기	Sohbette sor
Backup	Резервная копия	Copia	备份	백업	Yedek
Conversation archived	Диалог архивирован	Conversación archivada	对话已归档	대화가 보관되었습니다	Sohbet arşivlendi
Conversation deleted	Диалог удалён	Conversación eliminada	对话已删除	대화가 삭제되었습니다	Sohbet silindi
Delete	Удалить	Eliminar	删除	삭제	Sil
No rules saved	Правил пока нет	Sin reglas guardadas	暂无保存的规则	저장된 규칙이 없습니다	Kayıtlı kural yok
Pin	Закрепить	Fijar	固定	고정	Sabitle
Pinned	Закреплено	Fijado	已固定	고정됨	Sabitlendi
Rule or fact	Правило или факт	Regla o dato	规则或事实	규칙 또는 사실	Kural veya bilgi
Rules & Memory	Правила и память	Reglas y memoria	规则与记忆	규칙 및 메모리	Kurallar ve Bellek
Title	Заголовок	Título	标题	제목	Başlık
Undo	Отменить	Deshacer	撤销	실행 취소	Geri al
7d	7 дн.	7 d	7天	7일	7g
30d	30 дн.	30 d	30天	30일	30g
All time	Всё время	Todo	全部时间	전체 기간	Tüm zamanlar
Ask a side question	Задайте побочный вопрос	Haz una pregunta aparte	输入临时旁白问题	보조 질문을 입력하세요	Yan soru sor
Cached	Кэш	Caché	缓存	캐시	Önbellekte
Compact	Сжать	Compactar	压缩	압축	Sıkıştır
Compact conversation	Сжать диалог	Compactar conversación	压缩对话	대화 압축	Sohbeti sıkıştır
Compacted context	Сжатый контекст	Contexto compactado	已压缩上下文	압축된 컨텍스트	Sıkıştırılmış bağlam
Context compacted	Контекст сжат	Contexto compactado	上下文已压缩	컨텍스트를 압축했습니다	Bağlam sıkıştırıldı
Delegate	Делегировать	Delegar	委派	위임	Devret
Delegated to {agent}	Передано агенту {agent}	Delegado a {agent}	已委派给 {agent}	{agent}에게 위임됨	{agent} ajanına devredildi
Est. cost	Оценка расхода	Costo est.	预估费用	예상 비용	Tahmini maliyet
Handoff from {model}	Передача с {model}	Relevo desde {model}	从 {model} 接续	{model}에서 인계됨	{model} modelinden devralındı
Listening	Слушаю	Escuchando	正在聆听	듣는 중	Dinleniyor
Microphone blocked	Микрофон заблокирован	Micrófono bloqueado	麦克风已被阻止	마이크가 차단되었습니다	Mikrofon engellendi
No usage yet	Пока нет использования	Sin uso todavía	暂无用量记录	사용 내역이 없습니다	Henüz kullanım yok
Copy the 127.0.0.1 URL from the finished tab — connection error is normal	Скопируйте адрес 127.0.0.1 из открывшейся вкладки — ошибка подключения ожидаема	Copia la URL 127.0.0.1 de la pestaña finalizada — el error de conexión es normal	从完成的标签页复制 127.0.0.1 网址 — 连接错误属正常现象	완료된 탭의 127.0.0.1 주소를 복사하세요 — 연결 오류는 정상입니다	Tamamlanan sekmeden 127.0.0.1 URL'sini kopyalayın — bağlantı hatası normaldir
Copy the code from the finished tab	Скопируйте код из открывшейся вкладки	Copia el código de la pestaña finalizada	从完成的标签页复制授权码	완료된 탭에서 코드를 복사하세요	Tamamlanan sekmeden kodu kopyalayın
Nothing to compact	Нечего сжимать	Nada que compactar	暂无可压缩内容	압축할 내용이 없습니다	Sıkıştırılacak içerik yok
Paste	Вставить	Pegar	粘贴	붙여넣기	Yapıştır
Side question	Побочный вопрос	Pregunta aparte	旁白提问	보조 질문	Yan soru
Stop recording	Остановить запись	Detener grabación	停止录音	녹음 중지	Kaydı durdur
Tokens	Токены	Tokens	Tokens	토큰	Tokenler
Turns	Ходы	Turnos	轮次	턴	Turlar
Usage & Cost	Использование и стоимость	Uso y costo	用量与费用	사용량 및 비용	Kullanım ve Maliyet
Voice input	Голосовой ввод	Entrada de voz	语音输入	음성 입력	Sesli giriş
Voice unavailable	Голосовой ввод недоступен	Entrada de voz no disponible	语音输入不可用	음성 입력을 사용할 수 없습니다	Ses kullanılamıyor
Web search	Поиск в сети	Búsqueda web	网页搜索	웹 검색	Web araması
CLI	CLI	CLI	CLI	CLI	CLI
Check again	Проверить снова	Comprobar de nuevo	重新检查	다시 확인	Tekrar kontrol et
Connect CLI	Подключить CLI	Conectar CLI	连接 CLI	CLI 연결	CLI bağla
Copied	Скопировано	Copiado	已复制	복사됨	Kopyalandı
Copy	Копировать	Copiar	复制	복사	Kopyala
Device code	Код устройства	Código de dispositivo	设备代码	기기 코드	Cihaz kodu
Not installed	Не установлен	No instalado	未安装	설치되지 않음	Kurulu değil
Sign in required	Требуется вход	Inicio de sesión requerido	需要登录	로그인 필요	Oturum açma gerekli
Sign in via CLI	Войти через CLI	Iniciar sesión vía CLI	通过 CLI 登录	CLI로 로그인	CLI üzerinden oturum aç
Binary path	Путь к бинарнику	Ruta del binario	二进制文件路径	바이너리 경로	İkili dosya yolu
Config directory	Каталог конфигурации	Directorio de configuración	配置目录	설정 디렉터리	Yapılandırma dizini
Enabled	Включён	Habilitado	已启用	사용 중	Etkin
Runtime	Среда	Entorno	运行时	런타임	Çalışma zamanı
General	Основные	General	常规	일반	Genel
Identity	Идентичность	Identidad	标识	식별	Kimlik
Config	Конфигурация	Configuración	配置	구성	Yapılandırma
Label	Метка	Etiqueta	标签	레이블	Etiket
Accent color	Акцентный цвет	Color de acento	强调色	강조 색상	Vurgu rengi
Configure manually	Настроить вручную	Configurar manualmente	手动配置	수동 구성	Manuel yapılandır
Add instance	Добавить экземпляр	Añadir instancia	添加实例	인스턴스 추가	Örnek ekle
Show more	Показать больше	Mostrar más	显示更多	더 보기	Daha fazla göster
Show less	Показать меньше	Mostrar menos	收起	접기	Daha az göster
Guided setup	Пошаговая настройка	Configuración guiada	引导配置	단계별 설정	Rehberli kurulum
Updates	Обновления	Actualizaciones	更新	업데이트	Güncellemeler
Configured	Настроенные	Configurados	已配置	구성됨	Yapılandırıldı
Available runtimes	Доступные среды	Entornos disponibles	可用运行时	사용 가능한 런타임	Mevcut çalışma zamanları
Step {step} of {total}	Шаг {step} из {total}	Paso {step} de {total}	第 {step} 步，共 {total} 步	{total}단계 중 {step}단계	Adım {step} / {total}
Method	Способ	Método	认证方式	방식	Yöntem
Unlock	Разблокировать	Desbloquear	解锁	잠금 해제	Kilidi aç
{count} rules recalled	Учтено правил: {count}	{count} reglas recordadas	已调用 {count} 条规则	규칙 {count}개 반영됨	{count} kural hatırlandı
Save encrypted	Сохранить в хранилище	Guardar cifrado	加密保存	암호화 저장	Şifreli kaydet
Decline	Отклонить	Rechazar	拒绝	거부	Reddet
Secret required	Требуется ключ	Se requiere secreto	需要密钥	키 필요	Gizli anahtar gerekli
Saved encrypted	Сохранено в хранилище	Guardado cifrado	已加密保存	암호화 저장됨	Şifreli kaydedildi
API key or token	API-ключ или токен	Clave API o token	API 密钥或令牌	API 키 또는 토큰	API anahtarı veya token
Secret request	Запрос ключа	Solicitud de secreto	密钥请求	키 요청	Gizli anahtar isteği
Model manifest	Манифест моделей	Manifiesto de modelos	模型清单	모델 매니페스트	Model manifesti
MCP endpoint	Конечная точка MCP	Punto de acceso MCP	MCP 端点	MCP 엔드포인트	MCP uç noktası
Manifest URL	URL манифеста	URL del manifiesto	清单 URL	매니페스트 URL	Manifest URL
Read & draft	Чтение и черновики	Lectura y borradores	只读与草稿	읽기 및 초안	Oku ve taslak oluştur
Built-in	Встроенный	Integrado	内置	기본 내장	Yerleşik
{count} models	{count} моделей	{count} modelos	{count} 个模型	모델 {count}개	{count} model
Clear	Очистить	Limpiar	清除	지우기	Temizle
Tools	Инструменты	Herramientas	工具	도구	Araçlar
Resources	Ресурсы	Recursos	资源	리소스	Kaynaklar
Shadow home path	Изолированный каталог	Directorio aislado	影子主目录	섀도우 홈 경로	Gölge ev yolu
Launch arguments	Аргументы запуска	Argumentos de inicio	启动参数	실행 인수	Başlatma argümanları
Desktop release	Десктоп-релиз	Versión de escritorio	桌面发布版本	데스크톱 릴리스	Masaüstü sürümü
Release	Релиз	Versión	发布版本	릴리스	Sürüm
Server release	Серверный релиз	Versión del servidor	服务端发布版本	서버 릴리스	Sunucu sürümü
Check for updates	Проверить обновления	Buscar actualizaciones	检查更新	업데이트 확인	Güncellemeleri kontrol et
Last checked	Последняя проверка	Última comprobación	上次检查	마지막 확인	Son kontrol
Last updated	Последнее обновление	Última actualización	上次更新	마지막 업데이트	Son güncelleme
Check desktop release	Проверить десктоп-релиз	Buscar versión de escritorio	检查桌面版本	데스크톱 릴리스 확인	Masaüstü sürümünü kontrol et
Latest release	Последний релиз	Última versión	最新版本	최신 릴리스	Son sürüm
Release notes	Примечания к релизу	Notas de la versión	发行说明	릴리스 노트	Sürüm notları
First session checklist	Первые шаги	Primeros pasos	首次使用清单	첫 사용 체크리스트	İlk oturum kontrol listesi
Set a password or skip this step to explore.	Задайте пароль или пропустите этот шаг, чтобы осмотреться.	Crea una contraseña o salta este paso para explorar la aplicación.	设置密码，或跳过此步骤先体验应用。	비밀번호를 설정하거나 이 단계를 건너뛰고 둘러보세요.	Parola belirleyin veya uygulamayı keşfetmek için bu adımı atlayın.
Choose Paper in Portfolio to practice with simulated funds.	В разделе «Портфель» выберите «Бумага», чтобы потренироваться с виртуальными средствами.	En Cartera, elige Papel para practicar con fondos simulados.	在“投资组合”中选择“模拟模式”，使用虚拟资金练习。	포트폴리오에서 모의투자를 선택해 가상 자금으로 연습하세요.	Sanal parayla pratik yapmak için Portföy bölümünde Deneme’yi seçin.
Open Data & APIs to enable market feeds when you need charts.	Чтобы видеть графики, откройте «Данные и API» и включите потоки рыночных данных.	Cuando necesites gráficos, abre Datos y APIs y activa las fuentes de datos de mercado.	需要图表时，打开“数据与 API”并启用行情源。	차트가 필요하면 데이터 및 API에서 시세 피드를 활성화하세요.	Grafiklere ihtiyaç duyduğunuzda Veri ve API'ler bölümünden piyasa verisi akışlarını etkinleştirin.
Add a wallet only when you’re ready. Paper works without one.	Добавьте кошелёк, когда будете готовы. В режиме «Бумага» он не нужен.	Añade una billetera cuando quieras. El modo Papel funciona sin ella.	准备好后再添加钱包。模拟模式无需钱包。	준비가 되면 지갑을 추가하세요. 모의투자는 지갑 없이도 가능합니다.	Hazır olduğunuzda cüzdan ekleyin. Deneme modu cüzdansız da çalışır.
Unsigned installer	Установщик без подписи	Instalador sin firmar	安装程序未签名	서명되지 않은 설치 프로그램	İmzasız yükleyici
Manifest verified	Манифест проверен	Manifiesto verificado	清单已验证	매니페스트 검증 완료	Bildirim dosyası doğrulandı
Release downloads	Файлы выпуска	Descargas de la versión	版本下载	릴리스 다운로드	Sürüm indirmeleri
Desktop release manifest is not published yet.	Манифест десктоп-релиза ещё не опубликован.	El manifiesto de escritorio aún no se ha publicado.	桌面发布清单尚未发布。	데스크톱 릴리스 매니페스트가 아직 게시되지 않았습니다.	Masaüstü sürüm manifesti henüz yayınlanmadı.
Could not check desktop release feed.	Не удалось проверить ленту десктоп-релизов.	No se pudo comprobar el canal de escritorio.	无法检查桌面发布源。	데스크톱 릴리스 피드를 확인할 수 없습니다.	Masaüstü sürüm akışı kontrol edilemedi.
ACP	ACP	ACP	ACP	ACP	ACP
Approval note	Примечание к подтверждению	Nota de aprobación	审批备注	승인 메모	Onay notu
Approval required	Требуется подтверждение	Aprobación requerida	需要审批	승인 필요	Onay gerekli
Approve	Подтвердить	Aprobar	批准	승인	Onayla
Approved	Подтверждено	Aprobado	已批准	승인됨	Onaylandı
Auto model	Автовыбор модели	Modelo automático	自动模型	자동 모델	Otomatik model
Available	Доступно	Disponible	可用	사용 가능	Kullanılabilir
Connect AI	Подключить ИИ	Conectar IA	连接 AI	AI 연결	YZ bağla
Delete conversation	Удалить диалог	Eliminar conversación	删除对话	대화 삭제	Sohbeti sil
A task event was missed. Refresh the source before acting.	Пропущено событие задачи. Обновите источник перед действием.	Se perdió un evento de tarea. Actualiza la fuente antes de actuar.	错过了一个任务事件。请在操作前刷新来源。	작업 이벤트를 놓쳤습니다. 진행하기 전에 소스를 새로 고치세요.	Bir görev olayı kaçırıldı. İşlem yapmadan önce kaynağı yenileyin.
A task event was missed. Replay protection is limited. Check activity before retrying.	Пропущено событие задачи. Защита от повтора ограничена. Перед повтором проверьте историю действий.	Se perdió un evento de tarea. La protección contra repeticiones es limitada. Revisa la actividad antes de reintentar.	错过了一个任务事件。防重放保护有限。重试前请检查活动记录。	작업 이벤트를 놓쳤습니다. 재실행 방지 기능이 제한됩니다. 재시도 전에 활동을 확인하세요.	Bir görev olayı kaçırıldı. Tekrar koruması sınırlı. Yeniden denemeden önce etkinliği kontrol edin.
Parameters do not match this script.	Параметры не соответствуют этому скрипту.	Los parámetros no coinciden con este script.	参数与此脚本不匹配。	매개변수가 이 스크립트와 일치하지 않습니다.	Parametreler bu betikle eşleşmiyor.
Pending verification	Ожидает проверки	Pendiente de verificación	待核实	확인 대기 중	Doğrulama bekleniyor
Check orders and fills before submitting again.	Перед повторной отправкой проверьте ордера и исполнения.	Revisa las órdenes y ejecuciones antes de volver a enviar.	再次提交前请检查订单和成交记录。	다시 제출하기 전에 주문과 체결 내역을 확인하세요.	Tekrar göndermeden önce emirleri ve gerçekleşen işlemleri kontrol edin.
Loading depth	Загрузка стакана	Cargando profundidad	正在加载深度	호가 깊이 불러오는 중	Derinlik yükleniyor
Missing depth	Нет данных стакана	Faltan datos de profundidad	缺少深度数据	호가 깊이 데이터 없음	Derinlik verisi eksik
No depth samples	Нет снимков стакана	Sin muestras de profundidad	没有深度样本	호가 깊이 표본 없음	Derinlik örneği yok
Sampled depth	Выборка стакана	Profundidad muestreada	采样深度	호가 깊이 표본	Örneklenmiş derinlik
Snapshot	Снимок	Instantánea	快照	스냅샷	Anlık görüntü
Could not read depth.	Не удалось прочитать стакан.	No se pudo leer la profundidad.	无法读取深度数据。	호가 깊이를 읽을 수 없습니다.	Derinlik okunamadı.
Could not read trades.	Не удалось прочитать сделки.	No se pudieron leer las operaciones.	无法读取成交记录。	체결 내역을 읽을 수 없습니다.	İşlemler okunamadı.
Recording incomplete or damaged.	Запись неполная или повреждена.	La grabación está incompleta o dañada.	记录不完整或已损坏。	기록이 불완전하거나 손상되었습니다.	Kayıt eksik veya hasarlı.
Missing trades	Нет данных о сделках	Faltan operaciones	缺少成交记录	체결 내역 없음	İşlem verisi eksik
Partial trades	Неполные данные о сделках	Datos de operaciones parciales	成交记录不完整	체결 내역 일부 누락	İşlem verisi eksik alındı
Recording gaps	Пробелы в записи	Lagunas en la grabación	记录缺口	기록 누락	Kayıt boşlukları
Trading stopped	Торговля остановлена	Operaciones detenidas	交易已停止	거래 중지됨	İşlemler durduruldu
Trading status unknown	Статус торговли неизвестен	Estado de operaciones desconocido	交易状态未知	거래 상태 알 수 없음	İşlem durumu bilinmiyor
Automation status unknown	Статус автоматизации неизвестен	Estado de automatización desconocido	自动化状态未知	자동화 상태 알 수 없음	Otomasyon durumu bilinmiyor
Automation stopped	Автоматизация остановлена	Automatización detenida	自动化已停止	자동화 중지됨	Otomasyon durduruldu
Pause automation	Приостановить автоматизацию	Pausar automatización	暂停自动化	자동화 일시 중지	Otomasyonu duraklat
Dismiss	Скрыть	Descartar	忽略	닫기	Kapat
Error	Ошибка	Error	错误	오류	Hata
From	С	Desde	从	시작	Başlangıç
Installed	Установлено	Instalado	已安装	설치됨	Kurulu
Maintenance window	Окно обслуживания	Ventana de mantenimiento	维护窗口	유지보수 시간대	Bakım penceresi
Mode	Режим	Modo	模式	모드	Mod
Models	Модели	Modelos	模型	모델	Modeller
New thread	Новый диалог	Nuevo hilo	新建会话	새 스레드	Yeni konu
Next	Далее	Siguiente	下一步	다음	Sonraki
Offline — waiting to reconnect	Нет сети — ожидание переподключения	Sin conexión — esperando reconexión	已离线 — 正在等待重新连接	오프라인 — 다시 연결 대기 중	Çevrimdışı — yeniden bağlanmak bekleniyor
Optional note	Необязательная заметка	Nota opcional	可选备注	선택 메모	İsteğe bağlı not
Pair this device	Привязать это устройство	Vincular este dispositivo	配对此设备	이 기기 페어링	Bu cihazı eşleştir
Pairing code	Код привязки	Código de vinculación	配对码	페어링 코드	Eşleştirme kodu
Pending	Ожидает	Pendiente	待处理	대기 중	Bekleyen
Pending approval	Ожидает подтверждения	Aprobación pendiente	待审批	승인 대기 중	Onay bekliyor
Read-only	Только чтение	Solo lectura	只读	읽기 전용	Salt okunur
Recover	Восстановить	Recuperar	恢复	복구	Kurtar
Reject	Отклонить	Rechazar	拒绝	거부	Reddet
Rename thread	Переименовать диалог	Renombrar hilo	重命名会话	스레드 이름 변경	Konuyu yeniden adlandır
Replace	Заменить	Reemplazar	替换	교체	Değiştir
Revoke	Отозвать	Revocar	撤销	취소	İptal et
Run in Chat	Запустить в чате	Ejecutar en el chat	在聊天中运行	채팅에서 실행	Sohbette çalıştır
SHA-256	SHA-256	SHA-256	SHA-256	SHA-256	SHA-256
Select	Выбрать	Seleccionar	选择	선택	Seç
Skip	Пропустить	Omitir	跳过	건너뛰기	Atla
Something went wrong	Что-то пошло не так	Algo salió mal	出现错误	문제가 발생했습니다	Bir şeyler ters gitti
Thinking	Размышление	Pensando	思考中	생각 중	Düşünüyor
Thread title	Название диалога	Título del hilo	会话标题	스레드 제목	Konu başlığı
Timezone	Часовой пояс	Zona horaria	时区	시간대	Saat dilimi
To	До	Hasta	至	종료	Bitiş
Try again	Повторить	Intentar de nuevo	重试	다시 시도	Tekrar dene
Unarchive conversation	Разархивировать диалог	Desarchivar conversación	取消归档对话	대화 보관 해제	Sohbeti arşivden çıkar
Unverified	Не проверено	No verificado	未验证	미확인	Doğrulanmadı
Update	Обновить	Actualizar	更新	업데이트	Güncelle
Use pairing code	Использовать код привязки	Usar código de vinculación	使用配对码	페어링 코드 사용	Eşleştirme kodunu kullan
Working	Выполняется	Procesando	处理中	작업 중	Çalışıyor
https://fased.example.com	https://fased.example.com	https://fased.example.com	https://fased.example.com	https://fased.example.com	https://fased.example.com
3-Line Break	Трёхлинейный прорыв	Ruptura de 3 líneas	三线反转图	삼선전환도	3-Çizgi Kırılım
Add ticker	Добавить тикер	Añadir ticker	添加代码	티커 추가	Sembol ekle
Add to watchlist	Добавить в список наблюдения	Añadir a la lista	添加到自选列表	관심 목록에 추가	İzleme listesine ekle
Ask	Продажа	Venta	卖盘	매도	Satış
Asks	Продавцы	Demandas	卖单簿	매도 호가	Satışlar
Bid	Покупка	Compra	买盘	매수	Alış
Bids	Покупатели	Ofertas	买单簿	매수 호가	Alışlar
Clear drawings	Очистить разметку	Borrar dibujos	清除绘图	드로잉 지우기	Çizimleri temizle
Cohorts	Когорты	Cohortes	交易员队列	코호트	Kohortlar
Cursor	Курсор	Cursor	光标	커서	İmleç
CVD	CVD	CVD	累积成交量差	누적 델타	CVD
Delta	Дельта	Delta	成交量差	델타	Delta
DOM	Стакан	DOM	盘口深度	호가창	DOM
Drawing tool	Инструмент разметки	Herramienta de dibujo	绘图工具	드로잉 도구	Çizim aracı
Fibonacci	Фибоначчи	Fibonacci	斐波那契	피보나치	Fibonacci
Filings	Отчёты SEC	Presentaciones SEC	SEC 公告	SEC 공시	Bildirimler
Footprint	Кластеры	Huella	足迹图	풋프린트	Ayak İzi
FRED series	Серия FRED	Serie FRED	FRED 序列	FRED 시리즈	FRED serisi
H-Line	Горизонталь	Línea H	水平线	수평선	Yatay Çizgi
Heikin Ashi	Хейкин Аши	Heikin Ashi	平均K线	하이킨 아시	Heikin Ashi
Intel	Интел	Intel	宏观情报	인텔	İstihbarat
Interval	Интервал	Intervalo	周期	주기	Aralık
Kagi	Каги	Kagi	卡吉图	카기	Kagi
Macro	Макро	Macro	宏观	거시경제	Makro
Mid	Середина	Medio	中间价	중간가	Orta
No footprint data	Нет данных футпринта	Sin datos de huella	暂无足迹数据	풋프린트 데이터 없음	Ayak izi verisi yok
Orderflow	Поток ордеров	Flujo de órdenes	订单流	오더플로우	Emir Akışı
Orderflow footprint canvas	Холст кластеров потока ордеров	Lienzo de huella del flujo	订单流足迹画布	오더플로우 풋프린트 캔버스	Emir akışı ayak izi tuvali
Orderflow views	Вкладки потока ордеров	Vistas de flujo	订单流视图	오더플로우 보기	Emir akışı görünümleri
overlays	объектов	capas	叠加层	오버레이	katmanlar
Point & Figure	Крестики-нолики	Punto y figura	点数图	포인트 앤 피겨	Puan ve Şekil
Range	Рендж	Rango	区间柱	레인지	Aralık
Renko	Ренко	Renko	砖形图	렌코	Renko
SEC CIK	SEC CIK	SEC CIK	SEC CIK 编号	SEC CIK	SEC CIK
Spread	Спред	Diferencial	点差	스프레드	Makas
Standard	Стандартный	Estándar	标准K线	표준 캔들	Standart
Style	Стиль	Estilo	图表样式	차트 스타일	Stil
Sync	Синхр.	Sinc.	联动	동기화	Eşitle
Sync crosshairs	Синхронизировать перекрестия	Sincronizar cursores	联动十字准线	십자선 동기화	Artı işaretlerini eşitle
Tape	Лента	Cinta	成交流	체결 테이프	İşlem Akışı
Tick	Тиковый	Tick	逐笔柱	틱	Tik
Ticker	Тикер	Ticker	代码	티커	Sembol
Trade	Торги	Mercado	行情图表	트레이드	Al-Sat
Trendline	Трендовая	Tendencia	趋势线	추세선	Trend Çizgisi
VAH	VAH	VAH	价值区高点	VAH	VAH
VAL	VAL	VAL	价值区低点	VAL	VAL
Venue	Площадка	Mercado	数据源	거래소	Platform
Vol	Объём	Vol.	量	거래량	Hcm
Volume	Объёмный	Volumen	成交量柱	거래량 바	Hacim
VPOC	VPOC	VPOC	成交量控制点	VPOC	VPOC
Watchlist	Наблюдение	Seguimiento	自选表	관심 목록	İzleme listesi
Watchlist venue	Площадка списка наблюдения	Mercado de la lista	自选数据源	관심 목록 거래소	İzleme listesi platformu
Allow localhost	Разрешить localhost	Permitir localhost	允许 localhost	localhost 허용	Localhost'a izin ver
Allowed tools	Разрешённые инструменты	Herramientas permitidas	允许的工具	허용된 도구	İzin verilen araçlar
Bearer token	Bearer-токен	Token Bearer	Bearer 令牌	Bearer 토큰	Bearer token
Clear key	Очистить ключ	Borrar clave	清除密钥	키 지우기	Anahtarı temizle
External MCP	Внешний MCP	MCP externo	外部 MCP	외부 MCP	Harici MCP
Fallback	Резерв	Respaldo	离线回退	폴백	Yedek
Not set	Не задан	Sin definir	未设置	미설정	Ayarlanmadı
Save client	Сохранить клиент	Guardar cliente	保存客户端	클라이언트 저장	İstemciyi kaydet
Server ID	ID сервера	ID del servidor	服务器 ID	서버 ID	Sunucu Kimliği
Test triage	Тест оценки	Probar triaje	测试评估	분류 테스트	Test triyajı
24h Vol	Объём 24ч	Vol. 24h	24小时成交量	24시간 거래량	24s Hacim
APAC	АТР	APAC	亚太	아태	APAC
Africa	Африка	África	非洲	아프리카	Afrika
All	Все	Todos	全部	전체	Tümü
Arbitrage	Арбитраж	Arbitraje	套利价差	차익 거래	Arbitraj
Bearish	Медвежий	Bajista	看跌	약세	Düşüş
Bullish	Бычий	Alcista	看涨	강세	Yükseliş
Category	Категория	Categoría	分类	카테고리	Kategori
Clusters	Кластеры	Clústeres	聚类	클러스터	Kümeler
Crypto	Крипто	Cripto	加密	크립토	Kripto
EU	ЕС	UE	欧洲	유럽	AB
Energy	Энергия	Energía	能源	에너지	Enerji
Events	События	Eventos	事件	이벤트	Olaylar
Geopolitics	Геополитика	Geopolítica	地缘政治	지정학	Jeopolitik
Kind	Тип	Tipo	类型	유형	Tür
LATAM	ЛАТАМ	LATAM	拉美	중남미	LATAM
MENA	БВСА	MENA	中东北非	중동·북아프리카	MENA
NA	Сев. Америка	Norteamérica	北美	북미	K. Amerika
Neutral	Нейтральный	Neutral	中性	중립	Nötr
Open chart	Открыть график	Abrir gráfico	打开图表	차트 열기	Grafiği aç
Predictions	Прогнозы	Predicciones	预测市场	예측 시장	Tahminler
Seismic	Сейсмика	Sísmico	地震	지진	Sismik
Urgency	Срочность	Urgencia	紧急度	긴급도	Aciliyet
pins	меток	pines	标记	핀	sabitlemeler
% change	% изм.	% cambio	涨跌幅 %	% 변동	% değişim
Above	Выше	Por encima	高于	이상	Üzerinde
Action	Действие	Acción	动作	작업	Eylem
Agent prompt	Промпт агента	Prompt de agente	代理提示	에이전트 프롬프트	Ajan istemi
Alerts	Оповещения	Alertas	告警	알림	Uyarılar
Alerts inbox	Входящие оповещения	Bandeja de alertas	告警收件箱	알림 수신함	Uyarı gelen kutusu
Allowed chat IDs	Разрешённые ID чатов	IDs de chat permitidos	允许的聊天 ID	허용된 채팅 ID	İzin verilen sohbet kimlikleri
Approval alerts	Оповещения об одобрении	Alertas de aprobación	审批提醒	승인 알림	Onay uyarıları
Authorized	Авторизован	Autorizado	已授权	승인됨	Yetkili
Below	Ниже	Por debajo	低于	이하	Altında
Bot token	Токен бота	Token del bot	机器人令牌	봇 토큰	Bot token
Clear kill switch	Снять стоп-кран	Desactivar paro	解除紧急熔断	킬 스위치 해제	Acil durdurmayı kaldır
Clear secret	Удалить секрет	Borrar secreto	清除密钥	시크릿 삭제	Gizli anahtarı temizle
Clear token	Удалить токен	Borrar token	清除令牌	토큰 삭제	Token'ı temizle
Command failed	Ошибка команды	Error de comando	命令失败	명령 실패	Komut başarısız
Command simulator	Симулятор команд	Simulador de comandos	命令模拟器	명령 시뮬레이터	Komut simülatörü
Comparator	Условие	Comparador	比较条件	비교 연산자	Karşılaştırıcı
Cooldown (s)	Пауза (с)	Enfriamiento (s)	冷却时间(秒)	재시도 대기(초)	Bekleme süresi (sn)
Critical	Критический	Crítico	严重	심각	Kritik
Cron schedule	Cron-расписание	Horario cron	Cron 计划	Cron 일정	Cron zamanlaması
Cross above	Пробой вверх	Cruce al alza	向上突破	상향 돌파	Yukarı kesişim
Cross below	Пробой вниз	Cruce a la baja	向下跌破	하향 돌파	Aşağı kesişim
Enable	Включить	Activar	启用	활성화	Etkinleştir
Enable Telegram bot	Включить Telegram-бота	Activar bot de Telegram	启用 Telegram 机器人	Telegram 봇 활성화	Telegram botunu etkinleştir
Enable webhook	Включить webhook	Activar webhook	启用 Webhook	웹훅 활성화	Webhook'u etkinleştir
Enter a valid numeric chat ID	Введите корректный числовой ID чата	Introduce un ID de chat numérico válido	请输入有效的数字聊天 ID	유효한 숫자 채팅 ID를 입력하세요	Geçerli bir sayısal sohbet kimliği girin
Failed to load automation	Не удалось загрузить автоматизацию	Error al cargar la automatización	加载自动化失败	자동화 불러오기 실패	Otomasyon yüklenemedi
Indicator	Индикатор	Indicador	技术指标	지표	Gösterge
Info	Инфо	Info	信息	정보	Bilgi
Kill switch	Стоп-кран	Paro de emergencia	紧急熔断	킬 스위치	Acil durdurma anahtarı
Kill switch alerts	Оповещения стоп-крана	Alertas de paro	紧急熔断告警	킬 스위치 알림	Acil durdurma uyarıları
Min spread %	Мин. спред %	Diferencial mín. %	最小价差 %	최소 스프레드 %	Min. makas %
Min urgency	Мин. срочность	Urgencia mín.	最低紧急度	최소 긴급도	Min. aciliyet
No alerts	Нет оповещений	Sin alertas	暂无告警	알림 없음	Uyarı yok
No triggers configured	Триггеры не настроены	Sin disparadores configurados	未配置触发器	설정된 트리거 없음	Yapılandırılmış tetikleyici yok
Notify	Уведомить	Notificar	仅通知	알림 전송	Bildir
Paper alert	Бумажный сигнал	Alerta en papel	模拟盘提醒	모의 알림	Kağıt işlem uyarısı
Prediction spread	Спред прогнозов	Diferencial de predicción	预测价差	예측 스프레드	Tahmin makası
Price	Цена	Precio	价格	가격	Fiyat
Run command	Выполнить команду	Ejecutar comando	运行命令	명령 실행	Komutu çalıştır
Save failed	Ошибка сохранения	Error al guardar	保存失败	저장 실패	Kaydetme başarısız
Save trigger	Сохранить триггер	Guardar disparador	保存触发器	트리거 저장	Tetikleyiciyi kaydet
Send test	Тест отправки	Enviar prueba	发送测试	테스트 전송	Test gönder
Severity	Важность	Severidad	严重级别	심각도	Önem derecesi
Signing secret	Секрет подписи	Secreto de firma	签名密钥	서명 시크릿	İmzalama sırrı
Simulator chat ID	ID чата симуляции	ID de chat simulado	模拟聊天 ID	시뮬레이터 채팅 ID	Simülatör sohbet kimliği
Telegram	Telegram	Telegram	Telegram	텔레그램	Telegram
Telegram bot	Telegram-бот	Bot de Telegram	Telegram 机器人	텔레그램 봇	Telegram botu
Telegram command	Команда Telegram	Comando de Telegram	Telegram 命令	텔레그램 명령	Telegram komutu
Test	Тест	Probar	测试	테스트	Test
Test failed	Ошибка теста	Prueba fallida	测试失败	테스트 실패	Test başarısız
Threshold	Порог	Umbral	阈值	임계값	Eşik
Trigger kind	Тип триггера	Tipo de disparador	触发器类型	트리거 유형	Tetikleyici türü
Import CSV	Импорт CSV	Importar CSV	导入 CSV	CSV 가져오기	CSV içe aktar
Test webhook	Тест webhook	Probar webhook	测试 Webhook	웹훅 테스트	Webhook'u test et
Browser notifications	Уведомления браузера	Notificaciones del navegador	浏览器通知	브라우저 알림	Tarayıcı bildirimleri
Test notification	Тест уведомления	Probar notificación	测试通知	알림 테스트	Test bildirimi
Granted	Разрешено	Concedido	已授权	허용됨	İzin verildi
Denied	Отклонено	Denegado	已拒绝	거부됨	Reddedildi
Unsupported	Не поддерживается	No compatible	不支持	지원되지 않음	Desteklenmiyor
Trigger name	Название триггера	Nombre del disparador	触发器名称	트리거 이름	Tetikleyici adı
Trigger saved	Триггер сохранён	Disparador guardado	触发器已保存	트리거 저장됨	Tetikleyici kaydedildi
Unread	Непрочитанные	No leídos	未读	읽지 않음	Okunmamış
Warning	Предупреждение	Advertencia	警告	경고	Uyarı
Webhook	Webhook	Webhook	Webhook	웹훅	Webhook
Webhook URL	URL webhook	URL de webhook	Webhook URL	웹훅 URL	Webhook URL
Webhook delivery	Доставка webhook	Entrega por webhook	Webhook 投递	웹훅 전송	Webhook teslimatı
{count} unread	{count} непроч.	{count} sin leer	{count} 条未读	읽지 않음 {count}	{count} okunmamış
Add lesson	Добавить урок	Añadir lección	添加经验	교훈 추가	Ders ekle
Backtest Avg R	Ср. R (бэктест)	R prom. backtest	回测平均 R	백테스트 평균 R	Backtest Ort. R
Cash	Свободно	Efectivo	现金	현금	Nakit
Closed trades	Закрытые сделки	Operaciones cerradas	已平仓数	청산 거래	Kapanan işlemler
Confirm	Подтвердить	Confirmar	确认	확인	Onayla
Cycle mode	Режим цикла	Modo de ciclo	周期模式	사이클 모드	Döngü modu
Cycle runner	Запуск цикла	Ejecutor de ciclo	周期运行器	사이클 실행	Döngü yürütücü
Daily loss	Дневной убыток	Pérdida diaria	当日亏损	일일 손실	Günlük kayıp
Decay	Затухание	Deterioro	衰减状态	감쇠 상태	Zayıflama
Desk seats	Места деска	Puestos de mesa	交易台席位	데스크 좌석	Masa koltukları
Equity	Капитал	Capital	总净值	순자산	Özkaynak
Equity curve	Кривая капитала	Curva de capital	资金曲线	자본 곡선	Özkaynak eğrisi
FasedScript	FasedScript	FasedScript	FasedScript	FasedScript	FasedScript
Gate 1: Plateau	Этап 1: Плато	Puerta 1: Meseta	第1关：参数高原	1단계: 플래토	Kapı 1: Plato
Gate 2: Permutation	Этап 2: Перестановки	Puerta 2: Permutación	第2关：排列检验	2단계: 순열 검정	Kapı 2: Permütasyon
Gate 3: Walk-Forward	Этап 3: Walk-Forward	Puerta 3: Walk-Forward	第3关：前向检验	3단계: 워크포워드	Kapı 3: İleri Yürüyüş
Gate 4: WF Permutation	Этап 4: Перест. WF	Puerta 4: Perm. WF	第4关：前向排列	4단계: WF 순열	Kapı 4: WF Permütasyon
Grade	Оценка	Calificación	评级	등급	Derece
Lab	Лаб	Lab	实验室	랩	Laboratuvar
Lessons	Уроки	Lecciones	经验教训	교훈	Dersler
Mark	Переоценка	Valorar	按市价估值	평가	İşaret fiyatı
Max DD	Макс. просадка	Caída máx.	最大回撤	최대 낙폭	Maks. Düşüş
Max daily loss (%)	Макс. убыток за день (%)	Pérdida diaria máx. (%)	日最大亏损 (%)	일일 최대 손실 (%)	Maks. günlük kayıp (%)
New script	Новый скрипт	Nuevo script	新建脚本	새 스크립트	Yeni betik
No journal entries	Записей в журнале нет	Sin registros en el diario	暂无日志记录	일지 기록 없음	Günlük kaydı yok
No pending tickets	Нет ожидающих тикетов	Sin tickets pendientes	暂无待审批订单	대기 티켓 없음	Bekleyen bilet yok
Open positions	Открытые позиции	Posiciones abiertas	持仓数	미결제 포지션	Açık pozisyonlar
Outcome	Исход	Resultado	结果	결과	Sonuç
Paper	Бумага	Papel	模拟模式	모의투자	Deneme
Paper Avg R	Ср. R (бумага)	R prom. papel	模拟平均 R	모의 평균 R	Deneme Ort. R
Paper ready	Готово к бумаге	Listo en papel	模拟就绪	모의 준비 완료	Denemeye hazır
Pending tickets	Ожидающие тикеты	Tickets pendientes	待审批订单	대기 티켓	Bekleyen biletler
Profit factor	Фактор прибыли	Factor de beneficio	盈亏比	수익 팩터	Kâr faktörü
Read only	Только чтение	Solo lectura	只读	읽기 전용	Salt okunur
Realized PnL	Реализ. PnL	PnL realizado	已实现盈亏	실현 손익	Gerçekleşen K/Z
Reset paper	Сбросить бумагу	Reiniciar papel	重置模拟账户	모의 계좌 초기화	Denemeyi sıfırla
Return	Доходность	Retorno	收益率	수익률	Getiri
Risk limits	Лимиты риска	Límites de riesgo	风控限额	리스크 한도	Risk limitleri
Risk per trade (%)	Риск на сделку (%)	Riesgo por operación (%)	单笔风险 (%)	거래당 리스크 (%)	İşlem başına risk (%)
Rule	Правило	Regla	规则	규칙	Kural
Run 8-Seat Cycle	Запустить 8-Seat цикл	Ejecutar ciclo 8-Seat	运行 8 席位周期	8-Seat 사이클 실행	8 Koltuklu Döngü Çalıştır
Run backtest	Запустить бэктест	Ejecutar backtest	运行回测	백테스트 실행	Backtest çalıştır
Save limits	Сохранить лимиты	Guardar límites	保存限额	한도 저장	Limitleri kaydet
Invalid strategy settings	Некорректные настройки стратегии	Configuración de estrategia no válida	策略设置无效	전략 설정이 올바르지 않습니다	Geçersiz strateji ayarları
Save the current script before creating a task. Use a new ID for an edited built-in script.	Сохраните текущий скрипт перед созданием задачи. Если вы изменили встроенный скрипт, укажите новый ID.	Guarda el script actual antes de crear una tarea. Si modificaste un script integrado, usa un ID nuevo.	请先保存当前脚本，再创建任务。如果修改了内置脚本，请使用新 ID。	작업을 만들기 전에 현재 스크립트를 저장하세요. 내장 스크립트를 수정한 경우 새 ID를 사용하세요.	Görev oluşturmadan önce geçerli betiği kaydedin. Yerleşik bir betiği düzenlediyseniz yeni bir kimlik kullanın.
Save script	Сохранить скрипт	Guardar script	保存脚本	스크립트 저장	Betiği kaydet
Script ID	ID скрипта	ID del script	脚本 ID	스크립트 ID	Betik Kimliği
Script editor	Редактор скрипта	Editor de scripts	脚本编辑器	스크립트 편집기	Betik düzenleyici
Shadow	Тень	Sombra	影子模式	섀도우	Gölge
Sharpe	Шарп	Sharpe	夏普比率	샤프 비율	Sharpe
Source code	Исходный код	Código fuente	源代码	소스 코드	Kaynak kod
Trade journal	Торговый журнал	Diario de operaciones	交易日志	매매 일지	İşlem günlüğü
Trades	Сделки	Operaciones	交易数	거래 수	İşlemler
Validation	Валидация	Validación	验证	검증	Doğrulama
Win rate	Винрейт	Tasa de acierto	胜率	승률	Kazanma oranı
Buy	Покупка	Compra	买入	매수	Al
Sell	Продажа	Venta	卖出	매도	Sat
Ticks	Тики	Ticks	逐笔成交	틱	Tikler
Estimated	Оценка	Estimado	估算	추정	Tahmini
DOM unavailable for this venue	Стакан недоступен для этой площадки	Libro de órdenes no disponible para este mercado	该交易场所暂不支持深度盘口	이 거래소에서는 호가창을 사용할 수 없습니다	Bu platform için DOM kullanılamıyor
Tape unavailable for this venue	Лента сделок недоступна для этой площадки	Cinta de operaciones no disponible para este mercado	该交易场所暂不支持逐笔成交流	이 거래소에서는 체결 내역을 사용할 수 없습니다	Bu platform için işlem akışı kullanılamıyor
Indicator script	Индикаторный скрипт	Script de indicador	指标脚本	지표 스크립트	Gösterge betiği
Desk	Деск	Mesa	交易台	데스크	Masa
Desk mode	Режим деска	Modo de mesa	交易台模式	데스크 모드	Masa modu
Desk cycle	Цикл деска	Ciclo de mesa	交易台周期	데스크 사이클	Masa döngüsü
Plot on chart	Показать на графике	Mostrar en gráfico	在图表绘制	차트에 표시	Grafikte çiz
Create trigger	Создать триггер	Crear disparador	创建触发器	트리거 생성	Tetikleyici oluştur
Save lesson	Сохранить правило	Guardar lección	保存经验	교훈 저장	Dersi kaydet
Filter markets	Фильтр рынков	Filtrar mercados	筛选市场	마켓 필터	Piyasaları filtrele
Install package	Установить пакет	Instalar paquete	安装组件	패키지 설치	Paketi kur
Direction	Направление	Dirección	方向	방향	Yön
Confidence	Уверенность	Confianza	置信度	신뢰도	Güven
Thesis	Тезис	Tesis	逻辑依据	근거	Tez
Signals	Сигналы	Señales	信号	신호	Sinyaller
Auth	Авторизация	Autenticación	鉴权方式	인증 방식	Yetkilendirme
Origin	Источник	Origen	源地址	출처	Köken
Limit	Лимит	Límite	限价	지정가	Limit
Strike	Страйк	Strike	行权价	행사가	Kullanım fiyatı
Ticket	Заявка	Boleta	下单票据	주문 티켓	Bilet
Semi-Auto	Полуавто	Semiauto	半自动	반자동	Yarı Otomatik
AI	ИИ	IA	AI	AI	YZ
Market	Рыночный	Mercado	市价	시장가	Piyasa
Bracket	Брекет	Bracket	括号止盈止损	브래킷	Kademe
Trailing ATR	Трейлинг ATR	Trailing ATR	ATR 移动止损	ATR 추적손절	Takip Eden ATR
Grid	Сетка	Rejilla	网格	그리드	Izgara
DCA	DCA	DCA	定投 DCA	적립 DCA	DCA
TWAP	TWAP	TWAP	时间加权 TWAP	분할 TWAP	TWAP
Stop price	Стоп-цена	Precio stop	止损价	손절가	Zarar durdur fiyatı
Target price	Тейк-цена	Precio objetivo	止盈价	목표가	Hedef fiyat
ATR multiplier	Множитель ATR	Multiplicador ATR	ATR 倍数	ATR 배수	ATR çarpanı
Grid lower	Нижняя сетка	Límite inferior	网格下限	그리드 하단	Izgara alt sınırı
Grid upper	Верхняя сетка	Límite superior	网格上限	그리드 상단	Izgara üst sınırı
Grid levels	Уровни сетки	Niveles de rejilla	网格层数	그리드 단계	Izgara seviyeleri
Slices	Части	Tramos	拆分笔数	분할 횟수	Dilimler
Cadence (sec)	Интервал (с)	Cadencia (s)	间隔(秒)	간격(초)	Sıklık (sn)
Max order	Макс. ордер	Orden máx.	单笔上限	최대 주문	Maks. emir
Order side	Сторона ордера	Lado de orden	买卖方向	주문 방향	Emir yönü
Watchlists	Списки наблюдения	Listas de seguimiento	自选列表	관심 목록	İzleme listeleri
Solana	Solana	Solana	Solana	Solana	Solana
Lighter	Lighter	Lighter	Lighter	Lighter	Lighter
Polymarket	Polymarket	Polymarket	Polymarket	Polymarket	Polymarket
Conflict	Конфликт	Conflicto	冲突动态	분쟁	Çatışma
Signal	Сигнал	Señal	信号	시그널	Sinyal
Data & Feeds	Данные и каналы	Datos y fuentes	数据与订阅源	데이터 및 피드	Veri ve Akışlar
Data & APIs	Данные и API	Datos y APIs	数据与 API	데이터 및 API	Veri ve API'ler
Exchanges	Биржи	Exchanges	交易所	거래소	Borsalar
Chain RPCs	RPC сетей	RPCs de cadena	链上 RPC	체인 RPC	Zincir RPC'leri
Data Feed	Поток данных	Flujo de datos	数据流	데이터 피드	Veri Akışı
Trading API	Торговый API	API de trading	交易 API	거래 API	İşlem API'si
Default Chart Source	График по умолчанию	Fuente de gráfico predeterminada	默认图表源	기본 차트 소스	Varsayılan Grafik Kaynağı
Add custom source	Добавить свой источник	Agregar fuente personalizada	添加自定义数据源	사용자 지정 소스 추가	Özel kaynak ekle
Endpoint URL	URL конечной точки	URL del endpoint	端点 URL	엔드포인트 URL	Uç Nokta URL
Enable feeds in Settings	Включите каналы в настройках	Activa fuentes en Configuración	在设置中启用数据源	설정에서 피드 활성화	Ayarlar'dan akışları etkinleştirin
News Wire	Лента новостей	Canal de noticias	新闻快讯	뉴스 와이어	Haber Akışı
Prediction Markets	Рынки предсказаний	Mercados de predicción	预测市场	예측 시장	Tahmin Piyasaları
Macro & Filings	Макро и отчёты	Macro y registros	宏观与申报	거시 및 공시	Makro ve Bildirimler
Footprint (Orderflow)	Футпринт (Orderflow)	Footprint (Orderflow)	足迹图 (订单流)	풋프린트 (오더플로우)	Ayak İzi (Emir Akışı)
Private Key	Приватный ключ	Clave privada	私钥	개인 키	Özel Anahtar
Watch Only	Только наблюдение	Solo lectura	仅观察	조회 전용	Yalnızca İzle
Connections	Подключения	Conexiones	连接绑定	연결 설정	Bağlantılar
Hardware	Аппаратный	Hardware	硬件钱包	하드웨어	Donanım
Encrypted Backup	Шифрованная копия	Respaldo cifrado	加密备份	암호화 백업	Şifreli Yedek
Freeze	Заморозить	Congelar	冻结	동결	Dondur
Unfreeze	Разморозить	Descongelar	解冻	동결 해제	Dondurmayı Kaldır
Approve & Execute	Подтвердить и отправить	Aprobar y ejecutar	确认并执行	승인 및 실행	Onayla ve Yürüt
Sign on Hardware	Подписать на устройстве	Firmar en hardware	硬件设备签名	하드웨어 서명	Donanımda İmzala
Public Solana	Публичный Solana	Solana público	公共 Solana	공용 Solana	Herkese Açık Solana
Custom URL	Свой URL	URL personalizada	自定义 URL	사용자 지정 URL	Özel URL
Helius API Key	API-ключ Helius	Clave API de Helius	Helius API 密钥	Helius API 키	Helius API Anahtarı
RPC Provider	Провайдер RPC	Proveedor RPC	RPC 提供商	RPC 제공자	RPC Sağlayıcısı
Live	Live	En vivo	实盘	라이브	Canlı
Offline	Офлайн	Sin conexión	离线	오프라인	Çevrimdışı
Regions	Регионы	Regiones	地区	지역	Bölgeler
Set Owner Password	Задать пароль владельца	Definir contraseña de propietario	设置所有者密码	소유자 비밀번호 설정	Sahip Şifresi Belirle
Confirm Owner Password	Подтвердите пароль владельца	Confirmar contraseña de propietario	确认所有者密码	소유자 비밀번호 확인	Sahip Şifresini Onayla
Authorization	Авторизация	Autorización	权限验证	권한 인증	Yetkilendirme
Passkey	Ключ доступа	Passkey	通行密钥	패스키	Geçiş Anahtarı
Confirm with Passkey	Подтвердить ключом доступа	Confirmar con Passkey	使用通行密钥确认	패스키로 확인	Geçiş Anahtarı ile Onayla
Mine	Майнинг	Minar	挖矿	채굴	Madencilik
Sentiment	Настроение	Sentimiento	市场情绪	투자심리	Duyarlılık
Sentiment Pulse	Пульс настроений	Pulso de sentimiento	情绪脉搏	심리 펄스	Duyarlılık Nabzı
Set owner password	Задать пароль владельца	Establecer contraseña de propietario	设置所有者密码	소유자 비밀번호 설정	Sahip şifresi belirle
Set password & sign in	Сохранить пароль и войти	Establecer contraseña e iniciar sesión	设置密码并登录	비밀번호 설정 후 로그인	Şifre belirle ve oturum aç
New	Новый	Nuevo	新建	새로 만들기	Yeni
Activate	Активировать	Activar	启用	활성화	Etkinleştir
Activate for Mining	Активировать для майнинга	Activar para minería	启用挖矿功能	채굴 활성화	Madencilik için Etkinleştir
Activate for WEN Mining	Активировать для майнинга WEN	Activar para minería WEN	启用 WEN 挖矿	WEN 채굴 활성화	WEN Madenciliği için Etkinleştir
Activate for Trading & Swaps	Активировать торговлю и обмены	Activar trading y swaps	启用交易和兑换	거래 및 스왑 활성화	Al-Sat ve Takas için Etkinleştir
Active RPC connection	Активное RPC-подключение	Conexión RPC activa	当前 RPC 连接	활성 RPC 연결	Aktif RPC bağlantısı
Add Passkey	Добавить ключ доступа	Añadir Passkey	添加通行密钥	패스키 추가	Geçiş Anahtarı Ekle
Add Wallet	Добавить кошелек	Añadir billetera	添加钱包	지갑 추가	Cüzdan Ekle
Add Watch Wallet	Добавить кошелек наблюдения	Añadir billetera de observación	添加观察钱包	관찰 지갑 추가	İzleme Cüzdanı Ekle
Advanced controls	Расширенные настройки	Controles avanzados	高级控制	고급 설정	Gelişmiş kontroller
Allowed Trading Venues	Разрешенные торговые площадки	Mercados de trading permitidos	允许的交易场所	허용된 거래소	İzin Verilen Platformlar
Allowed actions	Разрешенные действия	Acciones permitidas	允许的操作	허용된 작업	İzin verilen işlemler
Allowed programs	Разрешенные программы	Programas permitidos	允许的程序	허용된 프로그램	İzin verilen programlar
Allowed recipients	Разрешенные получатели	Destinatarios permitidos	允许的接收地址	허용된 수신자	İzin verilen alıcılar
Approval & Limits	Подтверждение и лимиты	Aprobación y límites	审批与限额	승인 및 한도	Onay ve Limitler
Approval mode	Режим подтверждения	Modo de aprobación	审批模式	승인 모드	Onay modu
Assets	Активы	Activos	资产	자산	Varlıklar
Assigned Agents	Назначенные агенты	Agentes asignados	已分配代理	할당된 에이전트	Atanan Ajanlar
At least 12 characters	Не менее 12 символов	Al menos 12 caracteres	至少 12 个字符	최소 12자 이상	En az 12 karakter
Auto-approve ceiling (USD)	Потолок автоподтверждения (USD)	Tope de aprobación automática (USD)	自动批准上限（美元）	자동 승인 상한 (USD)	Otomatik onay tavanı (USD)
Auto-claim settled rewards	Автополучение наград	Reclamar recompensas automáticamente	自动领取已结算奖励	정산 보상 자동 수령	Kapanan ödülleri otomatik talep et
Auto-stake claimed WENSAT	Автостейкинг полученных WENSAT	Auto-stake de WENSAT reclamados	自动质押已领取的 WENSAT	수령한 WENSAT 자동 스테이킹	Talep edilen WENSAT'ı otomatik stake et
Backup RPC	Резервный RPC	RPC de respaldo	备用 RPC	백업 RPC	Yedek RPC
Backup RPC (optional)	Резервный RPC (необязательно)	RPC de respaldo (opcional)	备用 RPC（可选）	백업 RPC (선택 사항)	Yedek RPC (isteğe bağlı)
Backup RPC URL	URL резервного RPC	URL de RPC de respaldo	备用 RPC 地址	백업 RPC URL	Yedek RPC URL
Backup passphrase	Пароль резервной копии	Frase de respaldo	备份密码	백업 암호	Yedek parolası
Backup round settlement	Резервное завершение раундов	Liquidación de respaldo de rondas	备用回合结算	백업 라운드 정산	Yedek tur sonuçlandırma
Balances	Балансы	Saldos	余额	잔액	Bakiyeler
Change RPC	Сменить RPC	Cambiar RPC	更换 RPC	RPC 변경	RPC Değiştir
Check status	Проверить статус	Comprobar estado	检查状态	상태 확인	Durumu kontrol et
Command-line recovery	Восстановление через CLI	Recuperación por línea de comandos	命令行恢复	명령줄 복구	Komut satırı kurtarma
Confirm limit increase	Подтвердить увеличение лимита	Confirmar aumento de límite	确认提高限额	한도 상향 확인	Limit artışını onayla
Confirm remove	Подтвердить удаление	Confirmar eliminación	确认移除	제거 확인	Kaldırmayı onayla
Connections saved	Подключения сохранены	Conexiones guardadas	连接已保存	연결 저장됨	Bağlantılar kaydedildi
Copy address	Копировать адрес	Copiar dirección	复制地址	주소 복사	Adresi kopyala
Copy failed	Не удалось скопировать	Error al copiar	复制失败	복사 실패	Kopyalama başarısız
Create Wallet	Создать кошелек	Crear billetera	创建钱包	지갑 생성	Cüzdan Oluştur
Create recipient token account	Создать токен-счет получателя	Crear cuenta de token del destinatario	创建接收方代币账户	수신자 토큰 계정 생성	Alıcı token hesabı oluştur
Create your first wallet	Создайте первый кошелек	Crea tu primera billetera	创建您的第一个钱包	첫 번째 지갑 만들기	İlk cüzdanınızı oluşturun
Current Connection	Текущее подключение	Conexión actual	当前连接	현재 연결	Mevcut Bağlantı
Daily limit (SOL)	Дневной лимит (SOL)	Límite diario (SOL)	每日限额 (SOL)	일일 한도 (SOL)	Günlük limit (SOL)
Daily mining limit (SOL)	Дневной лимит майнинга (SOL)	Límite diario de minería (SOL)	每日挖矿限额 (SOL)	일일 채굴 한도 (SOL)	Günlük madencilik limiti (SOL)
Daily usage	Расход за день	Uso diario	今日用量	일일 사용량	Günlük kullanım
Decimals	Знаки после запятой	Decimales	小数位数	소수 자릿수	Ondalık basamak
Default wallet for AI agents	Кошелек ИИ-агентов по умолчанию	Billetera predeterminada para agentes IA	AI 代理默认钱包	AI 에이전트 기본 지갑	YZ ajanları için varsayılan cüzdan
Destination	Получатель	Destino	目标地址	수신 주소	Hedef
Digest	Дайджест	Resumen	摘要	다이제스트	Özet (Hash)
Download encrypted backup	Скачать зашифрованную копию	Descargar copia cifrada	下载加密备份	암호화 백업 다운로드	Şifreli yedeği indir
Enable Trading	Включить торговлю	Activar trading	启用交易	거래 활성화	Al-Sat'ı Etkinleştir
Encrypted backup	Зашифрованная копия	Copia cifrada	加密备份	암호화 백업	Şifreli yedek
Encrypted backup file	Файл зашифрованной копии	Archivo de copia cifrada	加密备份文件	암호화 백업 파일	Şifreli yedek dosyası
Encrypted inside signer	Шифруется внутри signer	Cifrado en el firmante	在签名器内加密保存	서명기 내부에 암호화 저장	İmzalayıcı içinde şifrelenmiş
Enter a Helius API key or Solana RPC URL	Введите API-ключ Helius или URL Solana RPC	Introduce una clave API de Helius o una URL RPC de Solana	请输入 Helius API 密钥或 Solana RPC 地址	Helius API 키 또는 Solana RPC URL을 입력하세요	Bir Helius API anahtarı veya Solana RPC URL girin
File	Файл	Archivo	文件	파일	Dosya
Filter activity	Фильтр активности	Filtrar actividad	筛选活动	활동 필터	Etkinliği filtrele
Fingerprint	Отпечаток	Huella digital	指纹	지문	Parmak izi
Frozen	Заморожен	Congelada	已冻结	동결됨	Dondurulmuş
Helius (Recommended)	Helius (рекомендуется)	Helius (Recomendado)	Helius（推荐）	Helius (권장)	Helius (Önerilen)
Invalid backup file	Некорректный файл копии	Archivo de copia no válido	无效的备份文件	유효하지 않은 백업 파일	Geçersiz yedek dosyası
Jupiter Swaps	Обмены Jupiter	Swaps de Jupiter	Jupiter 兑换	Jupiter 스왑	Jupiter Takasları
Latency	Задержка	Latencia	延迟	지연 시간	Gecikme
Later	Позже	Más tarde	稍后	나중에	Daha sonra
Limits	Лимиты	Límites	限额	한도	Limitler
Manual Trading	Ручная торговля	Trading manual	手动交易	수동 거래	Manuel Al-Sat
Max per round (SOL)	Макс. на раунд (SOL)	Máx. por ronda (SOL)	单回合上限 (SOL)	라운드당 최대 (SOL)	Tur başına maks. (SOL)
Max per trade (SOL)	Макс. на сделку (SOL)	Máx. por operación (SOL)	单笔上限 (SOL)	거래당 최대 (SOL)	İşlem başına maks. (SOL)
Max slippage	Макс. проскальзывание	Deslizamiento máx.	最大滑点	최대 슬리피지	Maks. kayma
More wallet options	Дополнительные опции кошелька	Más opciones de billetera	更多钱包选项	추가 지갑 옵션	Diğer cüzdan seçenekleri
Network fee	Комиссия сети	Comisión de red	网络费用	네트워크 수수료	Ağ ücreti
No activity yet	Пока нет активности	Aún no hay actividad	暂无活动	아직 활동이 없습니다	Henüz etkinlik yok
No wallets yet	Кошельков пока нет	Aún no hay billeteras	暂无钱包	아직 지갑이 없습니다	Henüz cüzdan yok
Open Mine	Открыть майнинг	Abrir Minar	打开挖矿	채굴 열기	Madenciliği Aç
Open Trade	Открыть торговлю	Abrir Trade	打开交易	거래 열기	Al-Sat'ı Aç
Owner Confirmation	Подтверждение владельца	Confirmación del propietario	所有者确认	소유자 확인	Sahip Onayı
Passed	Пройдено	Correcto	通过	통과	Geçti
Paste Solana address	Вставьте адрес Solana	Pega la dirección de Solana	粘贴 Solana 地址	Solana 주소 붙여넣기	Solana adresini yapıştırın
Paste Solana address or choose a wallet	Вставьте адрес Solana или выберите кошелек	Pega una dirección de Solana o elige una billetera	粘贴 Solana 地址或选择钱包	Solana 주소를 붙여넣거나 지갑 선택	Solana adresi yapıştırın veya cüzdan seçin
Price impact	Влияние на цену	Impacto en el precio	价格影响	가격 영향	Fiyat etkisi
Purpose	Назначение	Propósito	用途	용도	Amaç
RPC endpoint	Адрес RPC	Punto de conexión RPC	RPC 节点	RPC 엔드포인트	RPC uç noktası
Read-only balance tracking	Только просмотр баланса	Seguimiento de saldo de solo lectura	仅限只读余额追踪	읽기 전용 잔액 추적	Salt okunur bakiye takibi
Ready for Trading & Swaps?	Включить торговлю и обмены?	¿Listo para trading y swaps?	立即启用交易和兑换？	거래 및 스왑을 바로 활성화할까요?	Al-Sat ve Takas için hazır mısınız?
Ready for WEN Mining?	Включить майнинг WEN?	¿Listo para minar WEN?	立即启用 WEN 挖矿？	WEN 채굴을 바로 활성화할까요?	WEN Madenciliği için hazır mısınız?
Ready to mine	Готов к майнингу	Listo para minar	可开始挖矿	채굴 준비됨	Kazmaya hazır
Ready to trade	Готов к торговле	Listo para operar	可开始交易	거래 준비됨	İşleme hazır
Recipient	Получатель	Destinatario	接收方	수신자	Alıcı
Refresh balance	Обновить баланс	Actualizar saldo	刷新余额	잔액 새로고침	Bakiyeyi yenile
Refresh balances	Обновить балансы	Actualizar saldos	刷新全部余额	모든 잔액 새로고침	Bakiyeleri yenile
Remove wallet	Удалить кошелек	Eliminar billetera	移除钱包	지갑 제거	Cüzdanı kaldır
Restore wallet	Восстановить кошелек	Restaurar billetera	恢复钱包	지갑 복구	Cüzdanı geri yükle
Restored Wallet	Восстановленный кошелек	Billetera restaurada	已恢复的钱包	복구된 지갑	Geri Yüklenen Cüzdan
Review swap	Проверить обмен	Revisar swap	检查兑换	스왑 검토	Takası incele
Review transfer	Проверить перевод	Revisar transferencia	检查转账	전송 검토	Transferi incele
Route	Маршрут	Ruta	路径	경로	Rota
Save RPC	Сохранить RPC	Guardar RPC	保存 RPC	RPC 저장	RPC'yi kaydet
Save connections	Сохранить подключения	Guardar conexiones	保存连接	연결 저장	Bağlantıları kaydet
Save mining settings	Сохранить настройки майнинга	Guardar ajustes de minería	保存挖矿设置	채굴 설정 저장	Madencilik ayarlarını kaydet
Security	Безопасность	Seguridad	安全	보안	Güvenlik
Selected wallet	Выбранный кошелек	Billetera seleccionada	当前选中钱包	선택된 지갑	Seçili cüzdan
Setup needed	Требуется настройка	Requiere configuración	需要配置	설정 필요	Kurulum gerekli
Simulation	Симуляция	Simulación	模拟	시뮬레이션	Simülasyon
Solana Address	Адрес Solana	Dirección de Solana	Solana 地址	Solana 주소	Solana Adresi
Spending limits	Лимиты расходов	Límites de gasto	支出限额	지출 한도	Harcama limitleri
Standard Solana	Стандартные Solana	Solana estándar	标准 Solana	표준 Solana	Standart Solana
Technical details	Технические детали	Detalles técnicos	技术详情	기술 세부정보	Teknik detaylar
Test connection	Проверить связь	Probar conexión	测试连接	연결 테스트	Bağlantıyı test et
Trading & Agents	Торговля и агенты	Trading y agentes	交易与代理	거래 및 에이전트	Al-Sat ve Ajanlar
Trading Bots & Tasks	Торговые боты и задачи	Bots de trading y tareas	交易机器人与任务	트레이딩 봇 및 작업	İşlem Botları ve Görevler
Transfers	Переводы	Transferencias	转账	전송	Transferler
Unsaved changes	Несохраненные изменения	Cambios sin guardar	有未保存的更改	저장되지 않은 변경사항	Kaydedilmemiş değişiklikler
Update RPC	Обновить RPC	Actualizar RPC	更新 RPC	RPC 업데이트	RPC'yi güncelle
Vault Storage	Хранилище Vault	Almacenamiento Vault	金库存储	볼트 보관	Kasa Depolama
Wallet Created	Кошелек создан	Billetera creada	钱包已创建	지갑 생성됨	Cüzdan Oluşturuldu
Wallet QR code	QR-код кошелька	Código QR de la billetera	钱包二维码	지갑 QR 코드	Cüzdan QR kodu
Watch Address	Адрес наблюдения	Dirección de observación	观察地址	관찰 주소	İzleme Adresi
AI Providers	ИИ-провайдеры	Proveedores de IA	AI 提供商	AI 공급자	YZ Sağlayıcıları
Menu	Меню	Menú	菜单	메뉴	Menü
Dashboard data unavailable	Данные панели недоступны	Datos del panel no disponibles	仪表板数据不可用	대시보드 데이터를 사용할 수 없습니다	Genel Bakış verisi kullanılamıyor
Emergency Stop	Экстренная остановка	Parada de emergencia	紧急停止	비상 정지	Acil Durdurma
Portfolio	Портфель	Cartera	投资组合	포트폴리오	Portföy
Trading	Торговля	Trading	交易	트레이딩	Al-Sat
Manage	Управление	Gestionar	管理	관리	Yönet
Round	Раунд	Ronda	轮次	라운드	Tur
Pool	Пул	Pool	奖池	풀	Havuz
Miners	Майнеры	Mineros	矿工	마이너	Madenciler
Claimable	К получению	Reclamable	可领取	청구 가능	Talep edilebilir
No active orders	Нет активных ордеров	Sin órdenes activas	暂无活动订单	활성 주문 없음	Aktif emir yok
AI Triage	ИИ-сортировка	Triaje IA	AI 分流	AI 분류	YZ Triyajı
All regions	Все регионы	Todas las regiones	所有地区	모든 지역	Tüm bölgeler
Chart level	Уровень графика	Nivel de gráfico	图表水平	차트 레벨	Grafik seviyesi
Dry run	Пробный запуск	Simulacro	演练模式	모의 실행	Deneme çalıştırması
Edit Trigger	Изменить триггер	Editar disparador	编辑触发器	트리거 편집	Tetikleyiciyi Düzenle
Energy Shock Monitor	Монитор энергетических шоков	Monitor de choque energético	能源冲击监测	에너지 충격 모니터	Enerji Şoku Monitörü
{evaluated} checked · {fired} fired	{evaluated} проверено · {fired} сработало	{evaluated} revisados · {fired} activados	已检查 {evaluated} · 已触发 {fired}	{evaluated}개 확인 · {fired}개 실행	{evaluated} denetlendi · {fired} tetiklendi
Evaluation failed	Ошибка оценки	Evaluación fallida	评估失败	평가 실패	Değerlendirme başarısız
Failed to save trigger	Не удалось сохранить триггер	Error al guardar el disparador	保存触发器失败	트리거 저장 실패	Tetikleyici kaydedilemedi
Failed to update automation	Не удалось обновить автоматизацию	Error al actualizar la automatización	更新自动化失败	자동화 업데이트 실패	Otomasyon güncellenemedi
Min priority (%)	Мин. приоритет (%)	Prioridad mín. (%)	最低优先级 (%)	최소 우선순위 (%)	Min. öncelik (%)
New Trigger	Новый триггер	Nuevo disparador	新建触发器	새 트리거	Yeni Tetikleyici
Notification settings	Настройки уведомлений	Configuración de notificaciones	通知设置	알림 설정	Bildirim ayarları
Select chart drawing	Выберите разметку графика	Seleccionar dibujo del gráfico	选择图表绘图	차트 드로잉 선택	Grafik çizimi seç
Trigger name is required	Укажите название триггера	Se requiere el nombre del disparador	需要填写触发器名称	트리거 이름이 필요합니다	Tetikleyici adı gerekli
Triggers	Триггеры	Disparadores	触发器	트리거	Tetikleyiciler
Activate immediately	Активировать сразу	Activar de inmediato	立即启用	즉시 활성화	Hemen etkinleştir
Add step	Добавить шаг	Agregar paso	添加步骤	단계 추가	Adım ekle
AI Agent	ИИ-агент	Agente IA	AI 代理	AI 에이전트	YZ Ajanı
Always	Всегда	Siempre	始终	항상	Her zaman
Continuous	Непрерывно	Continuo	持续	연속	Sürekli
Create & Activate	Создать и активировать	Crear y activar	创建并启用	생성 및 활성화	Oluştur ve Etkinleştir
Create Workflow	Создать процесс	Crear flujo	创建工作流	워크플로우 생성	İş Akışı Oluştur
Cron expression	Выражение Cron	Expresión Cron	Cron 表达式	Cron 표현식	Cron ifadesi
Custom	Другое	Personalizado	自定义	사용자 지정	Özel
Default wallet	Кошелёк по умолчанию	Billetera predeterminada	默认钱包	기본 지갑	Varsayılan cüzdan
Describe what this task should monitor or execute	Опишите, что должна отслеживать или выполнять задача	Describe qué debe monitorear o ejecutar esta tarea	描述此任务应监控或执行的内容	이 작업이 모니터링하거나 실행할 내용을 설명하세요	Bu görevin neyi izleyeceğini veya yürüteceğini açıklayın
Downstream steps	Последующие шаги	Pasos siguientes	后续步骤	후속 단계	Alt akış adımları
Edit Task	Изменить задачу	Editar tarea	编辑任务	작업 편집	Görevi Düzenle
Event topic	Событие	Tema del evento	事件主题	이벤트 주제	Olay konusu
Execution & Limits	Выполнение и лимиты	Ejecución y límites	执行与限制	실행 및 제한	Yürütme ve Limitler
Failed to save task	Не удалось сохранить задачу	Error al guardar la tarea	保存任务失败	작업 저장 실패	Görev kaydedilemedi
Frequency	Частота	Frecuencia	频率	빈도	Sıklık
Interval unit	Единица интервала	Unidad de intervalo	间隔单位	간격 단위	Aralık birimi
Interval value	Значение интервала	Valor de intervalo	间隔值	간격 값	Aralık değeri
Max runs	Макс. запусков	Máx. ejecuciones	最大运行次数	최대 실행 횟수	Maks. çalıştırma
Max runs / USD cap	Макс. запусков / Лимит USD	Máx. ejecuciones / Tope USD	最大运行 / 美元上限	최대 실행 / USD 한도	Maks. çalıştırma / USD sınırı
Monitoring	Мониторинг	Monitoreo	监控	모니터링	İzleme
New Task	Новая задача	Nueva tarea	新建任务	새 작업	Yeni Görev
New Workflow	Новый процесс	Nuevo flujo	新建工作流	새 워크플로우	Yeni İş Akışı
Objective	Цель	Objetivo	目标	목표	Amaç
On Event	По событию	Al ocurrir evento	事件触发	이벤트 시	Olayda
On failure	При ошибке	Si falla	失败时	실패 시	Hata durumunda
On success	При успехе	Si tiene éxito	成功时	성공 시	Başarı durumunda
On threshold	По порогу	Al umbral	达到阈值时	임계값 도달 시	Eşik değerde
Remove step	Удалить шаг	Eliminar paso	移除步骤	단계 제거	Adımı kaldır
Research	Исследование	Investigación	研究	리서치	Araştırma
Review first	С проверкой	Revisar primero	先审核	먼저 검토	Önce incele
Role	Роль	Rol	角色	역할	Rol
Rules + AI	Правила + ИИ	Reglas + IA	规则 + AI	규칙 + AI	Kurallar + YZ
Rules (No AI)	Правила (без ИИ)	Reglas (sin IA)	规则（无 AI）	규칙 (AI 없음)	Kurallar (YZ Yok)
Save changes	Сохранить изменения	Guardar cambios	保存更改	변경 사항 저장	Değişiklikleri kaydet
Save Draft	Сохранить черновик	Guardar borrador	保存草稿	초안 저장	Taslağı Kaydet
Saving…	Сохранение…	Guardando…	正在保存…	저장 중…	Kaydediliyor…
Schedule preset	Шаблон расписания	Horario predefinido	计划预设	일정 프리셋	Program ön ayarı
Seconds	Секунды	Segundos	秒	초	Saniye
Single Task	Одиночная задача	Tarea única	单个任务	단일 작업	Tek Görev
Skills	Навыки	Habilidades	技能	스킬	Beceriler
Step category	Категория шага	Categoría del paso	步骤类别	단계 카테고리	Adım kategorisi
Step condition	Условие шага	Condición del paso	步骤条件	단계 조건	Adım koşulu
Step name	Название шага	Nombre del paso	步骤名称	단계 이름	Adım adı
Stop automatically on trend reversal	Останавливать автоматически при развороте тренда	Detener automáticamente ante reversión de tendencia	趋势反转时自动停止	추세 반전 시 자동 중지	Trend dönüşünde otomatik durdur
Task name is required.	Укажите название задачи.	El nombre de la tarea es obligatorio.	需要填写任务名称。	작업 이름이 필요합니다.	Görev adı gerekli.
USD cap	Лимит USD	Tope USD	美元上限	USD 한도	USD sınırı
Venue / Strategy	Площадка / Стратегия	Plataforma / Estrategia	场所 / 策略	거래소 / 전략	Platform / Strateji
When signal fires	При сигнале	Cuando haya señal	信号触发时	신호 발생 시	Sinyal tetiklendiğinde
Workflow	Процесс	Flujo	工作流	워크플로우	İş akışı
Roles	Роли	Roles	角色	역할	Roller
Task Templates	Шаблоны задач	Plantillas de tareas	任务模板	작업 템플릿	Görev Şablonları
Use template	Использовать шаблон	Usar plantilla	使用模板	템플릿 사용	Şablonu kullan
Activate (requires confirmation)	Активировать (требует подтверждения)	Activar (requiere confirmación)	启用（需确认）	활성화 (확인 필요)	Etkinleştir (onay gerektirir)
Activity Log	Журнал активности	Registro de actividad	活动日志	활동 로그	Etkinlik Günlüğü
Confirm delete	Подтвердить удаление	Confirmar eliminación	确认删除	삭제 확인	Silmeyi onayla
Connected Steps	Связанные шаги	Pasos conectados	关联步骤	연결된 단계	Bağlı Adımlar
Cost unconfirmed	Стоимость не подтверждена	Costo sin confirmar	费用未确认	비용 미확인	Maliyet doğrulanmadı
Recorded amount	Записанная сумма	Importe registrado	已记录金额	기록된 금액	Kaydedilen tutar
Cost	Стоимость	Costo	费用	비용	Maliyet
Default	По умолчанию	Predeterminado	默认	기본값	Varsayılan
Delete task	Удалить задачу	Eliminar tarea	删除任务	작업 삭제	Görevi sil
External input	Внешние данные	Entrada externa	外部输入	외부 입력	Harici girdi
Latest Run	Последний запуск	Última ejecución	最近运行	최근 실행	Son Çalıştırma
Link step	Связать шаг	Vincular paso	关联步骤	단계 연결	Adım bağla
Log level	Уровень логов	Nivel de registro	日志级别	로그 수준	Günlük seviyesi
Next task	Следующая задача	Siguiente tarea	下一个任务	다음 작업	Sonraki görev
No connected workflow steps.	Нет связанных шагов процесса.	No hay pasos de flujo conectados.	暂无关联的工作流步骤。	연결된 워크플로우 단계가 없습니다.	Bağlı iş akışı adımı yok.
No executions yet.	Запусков пока нет.	Aún no hay ejecuciones.	尚无执行记录。	아직 실행 기록이 없습니다.	Henüz çalıştırma yok.
No log entries yet.	Записей журнала пока нет.	Aún no hay registros.	尚无日志记录。	아직 로그 항목이 없습니다.	Henüz günlük kaydı yok.
Owner confirmation required before live activation	Перед запуском требуется подтверждение владельца	Se requiere confirmación del propietario antes de activar	实时启用前需要所有者确认	실행 활성화 전에 소유자 확인이 필요합니다	Canlı etkinleştirme öncesi sahip onayı gerekli
Remove link	Удалить связь	Quitar vínculo	移除关联	연결 제거	Bağlantıyı kaldır
Role / Strategy	Роль / Стратегия	Rol / Estrategia	角色 / 策略	역할 / 전략	Rol / Strateji
Runs / Errors	Запуски / Ошибки	Ejecuciones / Errores	运行 / 错误	실행 / 오류	Çalıştırma / Hatalar
Select a task to view details, run history, and activity logs.	Выберите задачу для просмотра деталей, истории запусков и журнала.	Selecciona una tarea para ver detalles, historial y registros.	选择任务以查看详情、运行历史和活动日志。	세부 정보, 실행 기록 및 활동 로그를 보려면 작업을 선택하세요.	Detayları, çalıştırma geçmişini ve etkinlik günlüklerini görmek için bir görev seçin.
Trigger	Триггер	Disparador	触发器	트리거	Tetikleyici
Trigger condition	Условие срабатывания	Condición del disparador	触发条件	트리거 조건	Tetikleyici koşulu
View all	Показать все	Ver todo	查看全部	모두 보기	Tümünü gör
Wallet / Market	Кошелёк / Рынок	Billetera / Mercado	钱包 / 市场	지갑 / 마켓	Cüzdan / Piyasa
Activation refused	Активация отклонена	Activación rechazada	启用被拒绝	활성화 거부됨	Etkinleştirme reddedildi
Automation paused	Автоматизация приостановлена	Automatización en pausa	自动化已暂停	자동화 일시 중지됨	Otomasyon duraklatıldı
Category filters	Фильтры категорий	Filtros de categoría	类别筛选	카테고리 필터	Kategori filtreleri
Clear search	Очистить поиск	Borrar búsqueda	清除搜索	검색 지우기	Aramayı temizle
Confirm activation	Подтвердить активацию	Confirmar activación	确认启用	활성화 확인	Etkinleştirmeyi onayla
Confirmation failed	Ошибка подтверждения	Error de confirmación	确认失败	확인 실패	Onay başarısız
Delete failed	Ошибка удаления	Error al eliminar	删除失败	삭제 실패	Silme başarısız
Drafts from Chat	Черновики из чата	Borradores del chat	来自聊天的草稿	채팅 초안	Sohbetten Taslaklar
Emergency stop active — automated tasks and triggers are halted.	Экстренная остановка активна — автоматические задачи и триггеры остановлены.	Parada de emergencia activa: las tareas y disparadores están detenidos.	紧急停止已激活——自动化任务和触发器已暂停。	비상 정지가 활성화되어 자동화 작업과 트리거가 중단되었습니다.	Acil durdurma aktif — otomatik görevler ve tetikleyiciler durduruldu.
Emergency stop failed	Ошибка экстренной остановки	Error en la parada de emergencia	紧急停止失败	비상 정지 실패	Acil durdurma başarısız
Failed to link step	Не удалось связать шаг	Error al vincular el paso	关联步骤失败	단계 연결 실패	Adım bağlanamadı
Failed to load tasks	Не удалось загрузить задачи	Error al cargar las tareas	加载任务失败	작업 불러오기 실패	Görevler yüklenemedi
Failed to pause task	Не удалось приостановить задачу	Error al pausar la tarea	暂停任务失败	작업 일시 중지 실패	Görev duraklatılamadı
Failed to remove link	Не удалось удалить связь	Error al quitar el vínculo	移除关联失败	연결 제거 실패	Bağlantı kaldırılamadı
Failed to resume automation	Не удалось возобновить автоматизацию	Error al reanudar la automatización	恢复自动化失败	자동화 재개 실패	Otomasyon devam ettirilemedi
Failed to stop task	Не удалось остановить задачу	Error al detener la tarea	停止任务失败	작업 중지 실패	Görev durdurulamadı
Failed to use template	Не удалось применить шаблон	Error al usar la plantilla	应用模板失败	템플릿 적용 실패	Şablon kullanılamadı
No tasks matching this filter.	Нет задач по этому фильтру.	No hay tareas con este filtro.	没有符合此筛选条件的任务。	이 필터와 일치하는 작업이 없습니다.	Bu filtreyle eşleşen görev yok.
Owner password is required.	Требуется пароль владельца.	Se requiere la contraseña del propietario.	需要所有者密码。	소유자 비밀번호가 필요합니다.	Sahip şifresi gerekli.
Passkey verification failed	Ошибка проверки ключа доступа	Error al verificar la clave de acceso	通行密钥验证失败	패스키 인증 실패	Geçiş anahtarı doğrulaması başarısız
Resume automation	Возобновить автоматизацию	Reanudar automatización	恢复自动化	자동화 재개	Otomasyonu sürdür
run	запуск	ejecución	次运行	회 실행	çalıştırma
Run failed	Ошибка запуска	Error de ejecución	运行失败	실행 실패	Çalıştırma başarısız
Search tasks	Поиск задач	Buscar tareas	搜索任务	작업 검색	Görev ara
Search tasks…	Поиск задач…	Buscar tareas…	搜索任务…	작업 검색…	Görev ara…
Sign in to manage tasks, event triggers, and alerts.	Войдите, чтобы управлять задачами, триггерами и уведомлениями.	Inicia sesión para gestionar tareas, disparadores y alertas.	登录以管理任务、事件触发器和警报。	작업, 이벤트 트리거 및 알림을 관리하려면 로그인하세요.	Görevleri, olay tetikleyicilerini ve uyarıları yönetmek için oturum açın.
Stop all automation	Остановить всю автоматизацию	Detener toda la automatización	停止全部自动化	모든 자동화 중지	Tüm otomasyonu durdur
Tasks list	Список задач	Lista de tareas	任务列表	작업 목록	Görev listesi
Tasks sections	Разделы задач	Secciones de tareas	任务分区	작업 섹션	Görev bölümleri
Templates, Roles & Skills	Шаблоны, роли и навыки	Plantillas, roles y habilidades	模板、角色与技能	템플릿, 역할 및 스킬	Şablonlar, Roller ve Beceriler
This immediately halts all active tasks, trading bots, and event triggers until you manually resume automation.	Это немедленно остановит все активные задачи, торговых ботов и триггеры до ручного возобновления.	Esto detiene de inmediato todas las tareas activas, bots y disparadores hasta que reanudes manualmente.	这将立即暂停所有活动任务、交易机器人和事件触发器，直到您手动恢复自动化。	수동으로 자동화를 재개할 때까지 모든 활성 작업, 트레이딩 봇 및 이벤트 트리거가 즉시 중단됩니다.	Bu, siz otomasyonu manuel olarak yeniden başlatana kadar tüm aktif görevleri, işlem botlarını ve olay tetikleyicilerini hemen durdurur.
Workflows	Процессы	Flujos	工作流	워크플로우	İş akışları
Links	Связи	Vínculos	关联	연결	Bağlantılar
No workflows yet. Connect tasks to run multi-step automations.	Процессов пока нет. Свяжите задачи для многошаговой автоматизации.	Aún no hay flujos. Conecta tareas para automatizaciones de varios pasos.	暂无工作流。连接任务以运行多步骤自动化。	아직 워크플로우가 없습니다. 작업을 연결해 다단계 자동화를 실행하세요.	Henüz iş akışı yok. Çok adımlı otomasyonlar için görevleri bağlayın.
Start	Старт	Inicio	起始	시작	Başlat
Step	Шаг	Paso	步骤	단계	Adım
Workflow graph	Граф процессов	Gráfico de flujos	工作流图谱	워크플로우 그래프	İş akışı grafiği
Breaking news	Срочные новости	Noticias urgentes	突发新闻	속보	Son dakika haberleri
Market update	Обновление рынка	Actualización del mercado	市场更新	시장 업데이트	Piyasa güncellemesi
Mining round	Раунд майнинга	Ronda de minería	挖矿轮次	채굴 라운드	Madencilik turu
Prediction odds	Коэффициенты прогнозов	Cuotas de predicción	预测赔率	예측 확률	Tahmin oranları
Strategy script	Скрипт стратегии	Script de estrategia	策略脚本	전략 스크립트	Strateji betiği
Failed to load news	Не удалось загрузить новости	Error al cargar las noticias	加载新闻失败	뉴스 불러오기 실패	Haberler yüklenemedi
Sync failed	Ошибка синхронизации	Error de sincronización	同步失败	동기화 실패	Eşitleme başarısız
No news feeds are currently enabled.	Новостные ленты сейчас не включены.	No hay fuentes de noticias activas.	当前未启用新闻源。	현재 활성화된 뉴스 피드가 없습니다.	Şu anda etkin haber akışı yok.
News filters	Фильтры новостей	Filtros de noticias	新闻筛选	뉴스 필터	Haber filtreleri
Headlines	Заголовки	Titulares	头条	헤드라인	Manşetler
Feeds	Ленты	Fuentes	订阅源	피드	Akışlar
Window	Период	Ventana	时间范围	기간	Pencere
Time window	Временное окно	Rango de tiempo	时间窗口	시간 범위	Zaman penceresi
Sort	Сортировка	Ordenar	排序	정렬	Sırala
Sort order	Порядок сортировки	Orden de clasificación	排序方式	정렬 순서	Sıralama düzeni
Latest	Новые	Recientes	最新	최신순	En yeni
Priority	Приоритет	Prioridad	优先级	우선순위	Öncelik
High	Высокий	Alta	高	높음	Yüksek
Med	Средний	Media	中	중간	Orta
Create Alert	Создать алерт	Crear alerta	创建警报	알림 생성	Uyarı Oluştur
Open source	Открыть источник	Abrir fuente	打开来源	출처 열기	Kaynağı aç
No headlines matching the active filters.	Нет заголовков по выбранным фильтрам.	No hay titulares que coincidan con los filtros.	没有符合当前筛选条件的新闻。	현재 필터와 일치하는 헤드라인이 없습니다.	Aktif filtrelerle eşleşen manşet yok.
No headlines synced yet for this window.	За этот период заголовки ещё не загружены.	Aún no hay titulares sincronizados en este rango.	此时间范围内尚未同步新闻。	이 기간에 동기화된 헤드라인이 아직 없습니다.	Bu pencere için henüz manşet eşitlenmedi.
Clear filters	Сбросить фильтры	Limpiar filtros	清除筛选	필터 초기화	Filtreleri temizle
Sync news now	Обновить новости	Sincronizar noticias ahora	立即同步新闻	지금 뉴스 동기화	Haberleri şimdi eşitle
Manage sources	Источники данных	Gestionar fuentes	管理来源	소스 관리	Kaynakları yönet
Reader and markets	Чтение и рынки	Lectura y mercados	阅读与市场	리더 및 마켓	Okuyucu ve piyasalar
Select a headline to inspect details.	Выберите заголовок для просмотра подробностей.	Selecciona un titular para ver los detalles.	选择一条新闻以查看详情。	세부 정보를 보려면 헤드라인을 선택하세요.	Detayları incelemek için bir manşet seçin.
Prediction venue	Площадка прогнозов	Plataforma de predicción	预测平台	예측 플랫폼	Tahmin platformu
No active markets for this filter.	Нет активных рынков по этому фильтру.	No hay mercados activos para este filtro.	此筛选条件下无活跃市场。	이 필터에 해당하는 활성 마켓이 없습니다.	Bu filtre için aktif piyasa yok.
Passwords do not match	Пароли не совпадают	Las contraseñas no coinciden	两次输入的密码不一致	비밀번호가 일치하지 않습니다	Şifreler eşleşmiyor
Trade submission failed	Не удалось отправить ордер	Error al enviar la orden	提交订单失败	주문 제출에 실패했습니다	İşlem gönderimi başarısız
Signer review unavailable for swap	Проверка подписи для обмена недоступна	Revisión del firmante no disponible para el intercambio	兑换的签名审查不可用	스왑 서명 검토를 사용할 수 없습니다	Takas için imzalayıcı incelemesi kullanılamıyor
Swap simulation failed; execution blocked	Симуляция обмена не удалась; выполнение заблокировано	La simulación del intercambio falló; ejecución bloqueada	兑换模拟失败，执行已阻止	스왑 시뮬레이션에 실패하여 실행이 차단되었습니다	Takas simülasyonu başarısız; yürütme engellendi
Minimum received	Минимум к получению	Mínimo recibido	最少收到	최소 수령액	Minimum alınacak
Swap submitted	Обмен отправлен	Intercambio enviado	兑换已提交	스왑이 제출되었습니다	Takas gönderildi
Swap failed	Ошибка обмена	Error en el intercambio	兑换失败	스왑에 실패했습니다	Takas başarısız
Cancel failed	Не удалось отменить	Error al cancelar	取消失败	취소에 실패했습니다	İptal başarısız
Create bot failed	Не удалось создать бота	Error al crear el bot	创建机器人失败	봇 생성에 실패했습니다	Bot oluşturma başarısız
Trade views	Разделы торговли	Vistas de trading	交易视图	거래 보기	Al-Sat görünümleri
Grid layout	Сетка графиков	Diseño de cuadrícula	图表布局	차트 레이아웃	Izgara düzeni
Resume trading	Возобновить торговлю	Reanudar trading	恢复交易	거래 재개	İşlemlere devam et
Emergency stop	Экстренная остановка	Parada de emergencia	紧急停止	긴급 정지	Acil durdurma
Trading paused by emergency stop	Торговля приостановлена экстренной остановкой	Trading pausado por parada de emergencia	交易已因紧急停止而暂停	긴급 정지로 거래가 일시 중지되었습니다	Al-Sat acil durdurma ile duraklatıldı
No market data feeds enabled	Источники рыночных данных не включены	No hay fuentes de datos de mercado habilitadas	未启用任何市场数据源	활성화된 시장 데이터 피드가 없습니다	Etkin piyasa veri akışı yok
Enable Data Feeds in Settings	Включить источники в настройках	Habilitar fuentes en Configuración	在设置中启用数据源	설정에서 데이터 피드 활성화	Ayarlar'dan Veri Akışlarını etkinleştirin
Create bot	Создать бота	Crear bot	创建机器人	봇 생성	Bot oluştur
New bot	Новый бот	Nuevo bot	新建机器人	새 봇	Yeni bot
No trading bots yet	Торговых ботов пока нет	Aún no hay bots de trading	暂无交易机器人	아직 거래 봇이 없습니다	Henüz işlem botu yok
1 overlay	1 слой	1 superposición	1 个图层	오버레이 1개	1 katman
Flip tokens	Поменять токены местами	Invertir tokens	互换代币	토큰 전환	Tokenleri çevir
Order type	Тип ордера	Tipo de orden	订单类型	주문 유형	Emir türü
Perp settings	Параметры фьючерсов	Ajustes de perpetuos	永续合约设置	무기한 설정	Vadeli ayarları
Margin mode	Режим маржи	Modo de margen	保证金模式	마진 모드	Teminat modu
Post-only	Только мейкер	Solo maker	只做挂单	포스트 온리	Yalnızca yapıcı (Post-only)
Reduce-only	Только сокращение	Solo reducción	只减仓	리듀스 온리	Yalnızca azaltma
Submit order	Разместить ордер	Enviar orden	提交订单	주문 제출	Emri gönder
Add bot	Добавить бота	Agregar bot	添加机器人	봇 추가	Bot ekle
Refresh orders	Обновить ордера	Actualizar órdenes	刷新订单	주문 새로고침	Emirleri yenile
Pending review	Ожидает проверки	Pendiente de revisión	待审核	검토 대기 중	İnceleme bekliyor
Risk/Reward	Риск/Доходность	Riesgo/Beneficio	盈亏比	손익비	Risk/Ödül
Failed to load paper desk	Не удалось загрузить демо-стол	Error al cargar la mesa de práctica	加载模拟交易台失败	모의 데스크를 불러오지 못했습니다	Deneme masası yüklenemedi
Desk control failed	Ошибка управления столом	Error en el control de la mesa	交易台控制失败	데스크 제어에 실패했습니다	Masa kontrolü başarısız
Failed to save limits	Не удалось сохранить лимиты	Error al guardar los límites	保存限额失败	한도 저장에 실패했습니다	Limitler kaydedilemedi
Desk cycle failed	Ошибка цикла стола	Error en el ciclo de la mesa	交易台周期运行失败	데스크 사이클 실행에 실패했습니다	Masa döngüsü başarısız
Ticket decision failed	Ошибка обработки заявки	Error en la decisión del ticket	工单审批失败	티켓 처리에 실패했습니다	Bilet kararı başarısız
Mark positions failed	Не удалось переоценить позиции	Error al actualizar precios de posiciones	更新持仓市值失败	포지션 평가 업데이트에 실패했습니다	Pozisyon işaretleme başarısız
Close position failed	Не удалось закрыть позицию	Error al cerrar la posición	平仓失败	포지션 청산에 실패했습니다	Pozisyon kapatma başarısız
Require approval	Требовать одобрение	Requerir aprobación	需要审批	승인 필요	Onay gerektir
Require validation	Требовать проверку	Requerir validación	需要验证	검증 필요	Doğrulama gerektir
Target	Цель	Objetivo	目标价	목표가	Hedef
Failed to load journal	Не удалось загрузить журнал	Error al cargar el diario	加载交易日志失败	저널을 불러오지 못했습니다	Günlük yüklenemedi
Failed to save lesson	Не удалось сохранить урок	Error al guardar la lección	保存经验失败	교훈 저장에 실패했습니다	Ders kaydedilemedi
Failed to delete lesson	Не удалось удалить урок	Error al eliminar la lección	删除经验失败	교훈 삭제에 실패했습니다	Ders silinemedi
Performance monitor	Монитор эффективности	Monitor de rendimiento	表现监控	성과 모니터	Performans izleyicisi
Risk blocks	Блокировки риска	Bloqueos de riesgo	风控拦截	리스크 차단	Risk engelleri
Score	Оценка	Puntuación	评分	점수	Skor
Risk	Риск	Riesgo	风险	리스크	Risk
No lessons saved yet	Уроков пока нет	Aún no hay lecciones guardadas	尚未保存任何经验	아직 저장된 교훈이 없습니다	Henüz kaydedilmiş ders yok
Failed to load strategies	Не удалось загрузить стратегии	Error al cargar las estrategias	加载策略失败	전략을 불러오지 못했습니다	Stratejiler yüklenemedi
Failed to save script	Не удалось сохранить скрипт	Error al guardar el script	保存脚本失败	스크립트 저장에 실패했습니다	Betik kaydedilemedi
Failed to delete script	Не удалось удалить скрипт	Error al eliminar el script	删除脚本失败	스크립트 삭제에 실패했습니다	Betik silinemedi
Backtest failed	Ошибка бэктеста	Error en el backtest	回测失败	백테스트에 실패했습니다	Backtest başarısız
Validation failed	Ошибка валидации	Error en la validación	验证失败	검증에 실패했습니다	Doğrulama başarısız
Failed to open run	Не удалось открыть запуск	Error al abrir la ejecución	打开记录失败	실행 기록을 열지 못했습니다	Çalıştırma açılamadı
Validate strategy	Проверить стратегию	Validar estrategia	验证策略	전략 검증	Stratejiyi doğrula
Needs review	Требует проверки	Requiere revisión	需要审查	검토 필요	İnceleme gerektirir
Recent runs	Недавние запуски	Ejecuciones recientes	最近运行	최근 실행	Son çalıştırmalar
Custom feeds	Пользовательские фиды	Fuentes personalizadas	自定义数据源	사용자 정의 피드	Özel akışlar
CSV OHLCV	CSV OHLCV	CSV OHLCV	CSV OHLCV	CSV OHLCV	CSV OHLCV
Paper Desk	Демо-стол	Mesa de práctica	模拟交易台	모의 데스크	Deneme Masası
Warming up	Прогрев	Calentando	预热中	준비 중	Isınıyor
Healthy	В норме	Saludable	正常	정상	Sağlıklı
Decaying	Ухудшается	Deteriorando	衰减中	저하 중	Zayıflıyor
Simulated	Симуляция	Simulado	已模拟	시뮬레이션됨	Simüle edildi
Blocked by risk	Отклонено риск-контролем	Bloqueado por riesgo	被风控拦截	리스크로 차단됨	Risk tarafından engellendi
Risk rejected	Отклонено по риску	Rechazado por riesgo	风控拒绝	리스크 거부	Risk reddetti
Benched	На паузе	En espera	已暂缓	대기 처리	Yedekte
Closed (Win)	Закрыто (Прибыль)	Cerrada (Ganancia)	已平仓（盈利）	청산 (수익)	Kapandı (Kazanç)
Closed (Loss)	Закрыто (Убыток)	Cerrada (Pérdida)	已平仓（亏损）	청산 (손실)	Kapandı (Kayıp)
Closed (Flat)	Закрыто (Ноль)	Cerrada (Neutral)	已平仓（持平）	청산 (보합)	Kapandı (Başabaş)
Trend	Тренд	Tendencia	趋势	추세	Trend
Mean reversion	Возврат к среднему	Reversión a la media	均值回归	평균 회귀	Ortalamaya dönüş
Breakout	Пробой	Ruptura	突破	돌파	Kırılım
Volatility	Волатильность	Volatilidad	波动率	변동성	Volatilite
Entry	Вход	Entrada	入场	진입	Giriş
Exit	Выход	Salida	出场	청산	Çıkış
Risk review	Проверка риска	Revisión de riesgo	风控复盘	리스크 검토	Risk incelemesi
Triggered	Сработал	Activado	已触发	트리거됨	Tetiklendi
{count} tokens	{count} токенов	{count} tokens	{count} 个令牌	{count} 토큰	{count} token
Copy code	Копировать код	Copiar código	复制代码	코드 복사	Kodu kopyala
Manage providers	Управление провайдерами	Gestionar proveedores	管理提供商	공급자 관리	Sağlayıcıları yönet
Workspace Solana RPC	Общий Solana RPC	RPC de Solana del espacio	工作区 Solana RPC	워크스페이스 Solana RPC	Çalışma Alanı Solana RPC
Workspace RPC	Общий RPC	RPC del espacio	工作区 RPC	워크스페이스 RPC	Çalışma Alanı RPC
Dedicated override	Отдельный RPC	RPC dedicado	独立覆盖	전용 재정의	Özel geçersiz kılma
Configure Workspace RPC	Настроить общий RPC	Configurar RPC del espacio	配置工作区 RPC	워크스페이스 RPC 설정	Çalışma Alanı RPC'sini Yapılandır
Use Workspace RPC	Использовать общий RPC	Usar RPC del espacio	使用工作区 RPC	워크스페이스 RPC 사용	Çalışma Alanı RPC'sini Kullan
Per-Wallet RPC Override	Отдельный RPC для кошелька	RPC dedicado para esta cartera	单钱包 RPC 覆盖	지갑별 RPC 재정의	Cüzdan Bazlı RPC Geçersiz Kılma
Save for all wallets	Сохранить для всех кошельков	Guardar para todas las carteras	为所有钱包保存	모든 지갑에 저장	Tüm cüzdanlar için kaydet
Helius API Key or URL	Ключ API или URL Helius	Clave API o URL de Helius	Helius API 密钥或 URL	Helius API 키 또는 URL	Helius API Anahtarı veya URL
Solana RPC	Solana RPC	Solana RPC	Solana RPC	Solana RPC	Solana RPC
Uses workspace RPC	Использует общий RPC	Usa el RPC del espacio	使用工作区 RPC	워크스페이스 RPC 사용 중	Çalışma alanı RPC'sini kullanır
Use dedicated RPC for this wallet	Указать отдельный RPC	Usar RPC dedicado para esta cartera	为此钱包使用专用 RPC	이 지갑 전용 RPC 사용	Bu cüzdan için özel RPC kullan
All wallets	Все кошельки	Todas las carteras	所有钱包	모든 지갑	Tüm cüzdanlar
Not configured	Не настроено	No configurado	未配置	설정되지 않음	Yapılandırılmadı
Scope	Область	Ámbito	范围	범위	Kapsam
Verified token	Проверенный токен	Token verificado	已验证代币	인증된 토큰	Doğrulanmış token
Refresh activity	Обновить активность	Actualizar actividad	刷新动态	활동 새로고침	Etkinliği yenile
View on Solscan	Открыть в Solscan	Ver en Solscan	在 Solscan 中查看	Solscan에서 보기	Solscan'da görüntüle
Sent	Отправлено	Enviado	已发送	보냄	Gönderildi
Self transfer	Перевод себе	Autotransferencia	自转账	자체 전송	Kendine transfer
On-chain transaction	Ончейн-транзакция	Transacción on-chain	链上交易	온체인 트랜잭션	Zincir üstü işlem
Permissions & Safety	Права и безопасность	Permisos y seguridad	权限与安全	권한 및 안전	İzinler ve Güvenlik
All Wallets	Все кошельки	Todas las carteras	所有钱包	전체 지갑	Tüm Cüzdanlar
Combined Holdings	Сводные активы	Saldos combinados	汇总持仓	통합 보유 자산	Birleşik Varlıklar
Multiple networks	Несколько сетей	Múltiples redes	多个网络	여러 네트워크	Birden çok ağ
Test network	Тестовая сеть	Red de pruebas	测试网络	테스트 네트워크	Test ağı
Wallet actions	Действия кошелька	Acciones de cartera	钱包操作	지갑 작업	Cüzdan eylemleri
RPC & Permissions	RPC и права	RPC y permisos	RPC 与权限	RPC 및 권한	RPC ve İzinler
Phantom / Backpack (Base58)	Phantom / Backpack (Base58)	Phantom / Backpack (Base58)	Phantom / Backpack (Base58)	Phantom / Backpack (Base58)	Phantom / Backpack (Base58)
Solana CLI (JSON)	Solana CLI (JSON)	Solana CLI (JSON)	Solana CLI (JSON)	Solana CLI (JSON)	Solana CLI (JSON)
Unmask	Показать	Mostrar	显示	표시	Maskeyi kaldır
Hide	Скрыть	Ocultar	隐藏	숨기기	Gizle
Auto-clearing in	Автоочистка через	Limpieza automática en	自动清除倒计时	자동 삭제까지	Otomatik temizleme süresi:
Clear & Close	Очистить и закрыть	Limpiar y cerrar	清除并关闭	지우고 닫기	Temizle ve Kapat
Asset	Актив	Activo	资产	자산	Varlık
Select asset	Выберите актив	Seleccionar activo	选择资产	자산 선택	Varlık seç
Search wallet tokens	Поиск токенов в кошельке	Buscar tokens en la cartera	搜索钱包代币	지갑 토큰 검색	Cüzdan tokenlerini ara
No matching tokens in wallet	Подходящих токенов в кошельке нет	No hay tokens coincidentes en la cartera	钱包中没有匹配的代币	지갑에 일치하는 토큰이 없습니다	Cüzdanda eşleşen token yok
Max	Макс.	Máx.	最大	최대	Maks.
Enter an amount greater than 0	Введите сумму больше 0	Introduce un importe mayor que 0	请输入大于 0 的数量	0보다 큰 금액을 입력하세요	0'dan büyük bir tutar girin
Enter a recipient address or choose a wallet	Введите адрес получателя или выберите кошелёк	Introduce una dirección o elige una cartera	请输入收款地址或选择钱包	받는 주소 입력 또는 지갑 선택	Bir alıcı adresi girin veya cüzdan seçin
Create recipient token account if needed (~0.00204 SOL)	Создать токен-аккаунт получателя при необходимости (~0.00204 SOL)	Crear cuenta de token del destinatario si hace falta (~0.00204 SOL)	如需要则创建收款代币账户（约 0.00204 SOL）	필요 시 수신자 토큰 계정 생성 (약 0.00204 SOL)	Gerekirse alıcı token hesabı oluştur (~0.00204 SOL)
Min SOL reserve floor	Мин. резерв SOL	Reserva mínima de SOL	最低 SOL 预留	최소 SOL 보유액	Min. SOL rezerv tabanı
Min per tx (SOL)	Мин. за операцию (SOL)	Mín. por operación (SOL)	单笔最小限额 (SOL)	건당 최소 한도 (SOL)	İşlem başına min. (SOL)
Risk Quotas & Token Guardrails	Квоты риска и защита токенов	Cuotas de riesgo y filtros de tokens	风控配额与代币护栏	리스크 할당량 및 토큰 보호	Risk Kotaları ve Token Korumaları
Daily USD cap	Дневной лимит USD	Límite diario USD	每日 USD 上限	일일 USD 한도	Günlük USD sınırı
Weekly USD cap	Недельный лимит USD	Límite semanal USD	每周 USD 上限	주간 USD 한도	Haftalık USD sınırı
Max tx / hour	Макс. транзакций / час	Máx. tx / hora	每小时最大交易数	시간당 최대 거래 수	Saatlik maks. işlem
Max tx / day	Макс. транзакций / день	Máx. tx / día	每日最大交易数	일일 최대 거래 수	Günlük maks. işlem
Daily loss breaker (USD)	Лимит дневного убытка (USD)	Límite de pérdida diaria (USD)	每日亏损熔断 (USD)	일일 손실 차단 한도 (USD)	Günlük kayıp kesicisi (USD)
Block tokens with active freeze authority	Блокировать токены с правом заморозки	Bloquear tokens con autoridad de congelación activa	拦截带冻结权限的代币	동결 권한이 활성화된 토큰 차단	Aktif dondurma yetkili tokenleri engelle
Minimum Shield organic score (0-100)	Мин. органический рейтинг Shield (0-100)	Puntuación orgánica mínima de Shield (0-100)	最低 Shield 自然交易分 (0-100)	최소 Shield 오가닉 점수 (0-100)	Minimum Shield organik skoru (0-100)
Auto-Sweep	Автоперевод	Barrido automático	自动归集	자동 스윕	Otomatik Süpürme
Auto-Sweep to Vault	Автоперевод в хранилище	Barrido automático a bóveda	自动归集至金库	금고로 자동 스윕	Kasaya Otomatik Süpür
Preview sweep	Проверить перевод	Vista previa de barrido	预览归集	스윕 미리보기	Süpürmeyi önizle
Automatically sweep excess SOL or tokens to a Vault or cold address	Автоматически переводить избыток SOL или токенов в хранилище или на холодный адрес	Transferir automáticamente el exceso de SOL o tokens a una bóveda o dirección fría	自动将超出预留的 SOL 或代币归集到金库或冷钱包地址	초과 SOL 또는 토큰을 금고나 콜드 주소로 자동 스윕	Fazla SOL veya tokenleri otomatik olarak Kasaya veya soğuk adrese aktarın
Sweep destination	Адрес назначения	Destino de barrido	归集目标	스윕 대상	Süpürme hedefi
Choose a Vault wallet or paste address	Выберите хранилище или вставьте адрес	Elige una bóveda o pega una dirección	选择金库钱包或粘贴地址	금고 지갑 선택 또는 주소 붙여넣기	Bir Kasa cüzdanı seçin veya adres yapıştırın
Sweep SOL when above	Переводить SOL выше порога	Barrer SOL cuando supere	SOL 超过此值时归集	SOL 초과 기준	SOL şu tutarı aştığında süpür
Keep SOL reserve	Оставлять резерв SOL	Mantener reserva SOL	保留 SOL 余额	SOL 보유 잔액	SOL rezervi tut
Sweep percentage	Процент перевода	Porcentaje de barrido	归集比例	스윕 비율	Süpürme yüzdesi
Also sweep earned SPL / Token-2022 tokens (WENSAT, cbBTC, USDC)	Также переводить токены SPL / Token-2022 (WENSAT, cbBTC, USDC)	También barrer tokens SPL / Token-2022 ganados (WENSAT, cbBTC, USDC)	同时归集获得的 SPL / Token-2022 代币（WENSAT、cbBTC、USDC）	획득한 SPL / Token-2022 토큰도 스윕 (WENSAT, cbBTC, USDC)	Kazanılan SPL / Token-2022 tokenlerini de süpür (WENSAT, cbBTC, USDC)
SOL to sweep	SOL к переводу	SOL a barrer	待归集 SOL	스윕 SOL	Süpürülecek SOL
Tokens to sweep	Токены к переводу	Tokens a barrer	待归集代币	스윕 토큰	Süpürülecek tokenler
Prepare Sweep	Подготовить перевод	Preparar barrido	准备归集	스윕 준비	Süpürmeyi Hazırla
Destination changes require owner confirmation	Смена адреса назначения требует подтверждения владельца	Cambiar el destino requiere confirmación del propietario	修改目标地址需所有者确认	대상 주소 변경 시 소유자 확인이 필요합니다	Hedef değişiklikleri sahip onayı gerektirir
Save sweep policy	Сохранить правило	Guardar política de barrido	保存归集策略	스윕 정책 저장	Süpürme politikasını kaydet
Edit limits	Изменить лимиты	Editar límites	编辑限额	한도 편집	Limitleri düzenle
1 SOL / trade · 5 SOL / day · Jupiter swaps & Trade	1 SOL / сделка · 5 SOL / день · Свопы Jupiter и торговля	1 SOL / operación · 5 SOL / día · Swaps Jupiter y Trade	单笔 1 SOL · 每日 5 SOL · Jupiter 兑换与交易	건당 1 SOL · 일일 5 SOL · Jupiter 스왑 및 거래	1 SOL / işlem · 5 SOL / gün · Jupiter takasları ve Al-Sat
Allow swapping any Solana token (Jupiter)	Разрешить обмен любых токенов Solana (Jupiter)	Permitir intercambiar cualquier token de Solana (Jupiter)	允许兑换任意 Solana 代币（Jupiter）	모든 Solana 토큰 스왑 허용 (Jupiter)	Herhangi bir Solana tokeni ile takasa izin ver (Jupiter)
Search token or paste mint	Поиск токена или вставьте mint	Buscar token o pegar mint	搜索代币或粘贴 Mint 地址	토큰 검색 또는 민트 주소 붙여넣기	Token ara veya mint yapıştır
Custom Solana token	Пользовательский токен Solana	Token personalizado de Solana	自定义 Solana 代币	사용자 지정 Solana 토큰	Özel Solana tokeni
Searching tokens...	Поиск токенов...	Buscando tokens...	正在搜索代币...	토큰 검색 중...	Tokenler aranıyor...
No tokens found	Токены не найдены	No se encontraron tokens	未找到代币	토큰을 찾을 수 없음	Token bulunamadı
Pay token	Отдаваемый токен	Token a pagar	支付代币	지불 토큰	Ödenecek token
Pay amount	Сумма к оплате	Cantidad a pagar	支付数量	지불 수량	Ödeme tutarı
Receive token	Получаемый токен	Token a recibir	接收代币	수령 토큰	Alınacak token
Refresh quote	Обновить котировку	Actualizar cotización	刷新报价	시세 새로고침	Fiyatı yenile
Token has active freeze authority	У токена активны права заморозки	El token tiene autoridad de congelación activa	该代币具有活跃的冻结权限	토큰에 활성 동결 권한이 있습니다	Tokenin aktif dondurma yetkisi var
Flagged by Jupiter Shield safety check	Предупреждение проверки Jupiter Shield	Marcado por la verificación Jupiter Shield	Jupiter Shield 安全检查发出警告	Jupiter Shield 안전 검사 경고	Jupiter Shield güvenlik kontrolü tarafından işaretlendi
Solana order mode	Режим ордера Solana	Modo de orden Solana	Solana 订单模式	Solana 주문 모드	Solana emir modu
Trailing	Трейлинг	Trailing	追踪止损	트레일링	Takip eden
OCO	OCO	OCO	OCO	OCO	OCO
Trigger engine	Движок триггера	Motor de disparador	触发引擎	트리거 엔진	Tetikleme motoru
Local Sovereign	Локальный	Local Soberano	本地自主	로컬 소버린	Yerel Bağımsız
On-Chain Escrow	Ончейн-эскроу	Escrow On-Chain	链上托管	온체인 에스크로	Zincir Üstü Emanet
Sell / Pay	Продажа / Оплата	Vender / Pagar	卖出 / 支付	매도 / 지불	Sat / Öde
Buy / Receive	Покупка / Получение	Comprar / Recibir	买入 / 接收	매수 / 수령	Al / Teslim Al
Trigger pay token	Токен оплаты триггера	Token de pago del disparador	触发支付代币	트리거 지불 토큰	Tetikleyici ödeme tokeni
Trigger receive token	Токен получения триггера	Token de recepción del disparador	触发接收代币	트리거 수령 토큰	Tetikleyici alış tokeni
Trigger amount	Сумма триггера	Cantidad del disparador	触发数量	트리거 수량	Tetikleyici tutarı
USD Price	Цена USD	Precio USD	美元价格	USD 가격	USD Fiyatı
Market Cap	Капитализация	Capitalización	市值	시가총액	Piyasa Değeri
Target market cap (USD)	Целевая капитализация (USD)	Capitalización objetivo (USD)	目标市值 (USD)	목표 시가총액 (USD)	Hedef piyasa değeri (USD)
Target price (USD)	Целевая цена (USD)	Precio objetivo (USD)	目标价格 (USD)	목표 가격 (USD)	Hedef fiyat (USD)
Target trigger value	Целевое значение	Valor objetivo	目标触发值	목표 트리거 값	Hedef tetikleme değeri
Trail drop (%)	Откат трейлинга (%)	Caída de trailing (%)	追踪回撤 (%)	트레일링 하락 (%)	Takip düşüşü (%)
Take Profit (USD)	Тейк-профит (USD)	Take Profit (USD)	止盈价格 (USD)	익절가 (USD)	Kâr Al (USD)
Stop Loss (USD)	Стоп-лосс (USD)	Stop Loss (USD)	止损价格 (USD)	손절가 (USD)	Zarar Durdur (USD)
Entry price (optional OTOCO)	Цена входа (опционально OTOCO)	Precio de entrada (OTOCO opcional)	入场价（可选 OTOCO）	진입가 (선택 OTOCO)	Giriş fiyatı (isteğe bağlı OTOCO)
Leave empty for immediate OCO	Оставьте пустым для мгновенного OCO	Dejar vacío para OCO inmediato	留空即立即启用 OCO	즉시 OCO는 비워 두세요	Anında OCO için boş bırakın
5 min	5 мин	5 min	5 分钟	5분	5 dk
4 hours	4 часа	4 horas	4 小时	4시간	4 saat
1 day	1 день	1 día	1 天	1일	1 gün
1 week	1 неделя	1 semana	1 周	1주	1 hafta
Self-custodial Solana PDA escrow (works offline)	Самостоятельный ончейн-эскроу Solana (работает офлайн)	Escrow PDA en Solana (funciona sin conexión)	自托管 Solana 链上 PDA 托管（离线有效）	자가 수탁 Solana PDA 에스크로 (오프라인 작동)	Kendi saklamalı Solana PDA emaneti (çevrimdışı çalışır)
Self-custodial local daemon · $0 edits · zero Privy vault	Локальный демон · $0 за правку · без стороннего хранилища	Demonio local · $0 al editar · sin custodia externa	本地自托管守护进程 · 修改免费 · 零第三方托管	로컬 자가 수탁 데몬 · 수정 무료 · 외부 보관 없음	Kendi saklamalı yerel servis · $0 düzenleme · sıfır harici kasa
Arm limit order	Создать лимитный ордер	Activar orden límite	启用限价单	지정가 주문 설정	Limit emrini kur
Arm trailing stop	Создать трейлинг-стоп	Activar trailing stop	启用追踪止损	트레일링 스톱 설정	Takip eden stopu kur
Arm OTOCO bracket	Создать OTOCO ордер	Activar orden OTOCO	启用 OTOCO 组合单	OTOCO 브래킷 설정	OTOCO kademesini kur
Arm OCO TP/SL	Создать OCO TP/SL	Activar OCO TP/SL	启用 OCO 止盈止损	OCO 익절/손절 설정	OCO KA/ZD kur
Start recurring DCA	Запустить регулярный DCA	Iniciar DCA recurrente	启动定期定投 DCA	정기 DCA 시작	Tekrarlı DCA başlat
Choose two different tokens	Выберите два разных токена	Elige dos tokens diferentes	请选择两个不同的代币	서로 다른 두 토큰을 선택하세요	İki farklı token seçin
Enter a valid trigger target	Введите корректную цель триггера	Ingresa un objetivo válido	请输入有效的触发目标	유효한 트리거 목표를 입력하세요	Geçerli bir tetikleyici hedefi girin
Trail percentage must be between 0.25% and 50%	Процент отката должен быть от 0.25% до 50%	El trailing debe estar entre 0.25% y 50%	追踪回撤比例须在 0.25% 至 50% 之间	트레일링 비율은 0.25%~50%여야 합니다	Takip yüzdesi %0,25 ile %50 arasında olmalıdır
Enter both Take Profit and Stop Loss prices	Укажите и тейк-профит, и стоп-лосс	Ingresa Take Profit y Stop Loss	请同时输入止盈和止损价格	익절가와 손절가를 모두 입력하세요	Hem Kâr Al hem de Zarar Durdur fiyatlarını girin
Stop Loss must be below Take Profit	Стоп-лосс должен быть ниже тейк-профита	Stop Loss debe ser menor que Take Profit	止损价必须低于止盈价	손절가는 익절가보다 낮아야 합니다	Zarar Durdur, Kâr Al fiyatının altında olmalıdır
Slices must be between 2 and 100	Количество ордеров должно быть от 2 до 100	Las partes deben estar entre 2 y 100	分批次数须在 2 到 100 之间	분할 횟수는 2~100 사이여야 합니다	Dilim sayısı 2 ile 100 arasında olmalıdır
Interval must be at least 60 seconds	Интервал должен быть не менее 60 секунд	El intervalo debe ser de al menos 60 segundos	时间间隔至少为 60 秒	주기는 최소 60초 이상이어야 합니다	Aralık en az 60 saniye olmalıdır
Failed to arm trigger	Не удалось создать триггер	No se pudo activar el disparador	创建触发单失败	트리거 설정 실패	Tetikleyici kurulamadı
Failed to update trigger	Не удалось обновить триггер	No se pudo actualizar el disparador	更新触发单失败	트리거 업데이트 실패	Tetikleyici güncellenemedi
Trigger armed	Триггер активирован	Disparador activado	触发单已启用	트리거가 설정되었습니다	Tetikleyici kuruldu
On-Chain	Ончейн	On-Chain	链上	온체인	Zincir Üstü
Select a Solana wallet to view holdings and triggers	Выберите кошелёк Solana для просмотра баланса и триггеров	Selecciona una billetera Solana para ver saldos y disparadores	选择 Solana 钱包以查看持仓和触发单	보유 자산과 트리거를 보려면 Solana 지갑을 선택하세요	Varlıkları ve tetikleyicileri görmek için bir Solana cüzdanı seçin
Action preset	Пресет действия	Acción predefinida	操作预设	작업 프리셋	Eylem ön ayarı
Trade / Solana triggers	Сделки и триггеры Solana	Trading y disparadores Solana	交易与 Solana 触发单	트레이딩 및 Solana 트리거	Al-Sat / Solana tetikleyicileri
Portfolio watchdog	Мониторинг портфеля	Vigilancia de portafolio	投资组合监控	포트폴리오 감시	Portföy gözcüsü
Vault Auto-Sweep	Авто-перевод в хранилище	Auto-barrido a bóveda	自动归集至金库	볼트 자동 스윕	Kasa Otomatik Süpürme
Manage wallets	Управление кошельками	Gestionar billeteras	管理钱包	지갑 관리	Cüzdanları yönet
WEN Mining · Auto-reveal, auto-claim & optional Vault sweep	WEN Mining · Авто-раскрытие, авто-выплата и перевод в хранилище	WEN Mining · Auto-revelado, auto-reclamo y barrido a bóveda	WEN 挖矿 · 自动揭示、自动领取与可选金库归集	WEN 마이닝 · 자동 공개, 자동 청구 및 선택적 볼트 스윕	WEN Madenciliği · Otomatik açıklama, otomatik talep ve isteğe bağlı Kasa süpürme
Solana swaps · Any SPL / Token-2022 token, triggers & bots	Обмен Solana · Любые SPL / Token-2022 токены, триггеры и боты	Swaps Solana · Cualquier token SPL / Token-2022, disparadores y bots	Solana 兑换 · 任意 SPL / Token-2022 代币、触发单与机器人	Solana 스왑 · 모든 SPL / Token-2022 토큰, 트리거 및 봇	Solana takasları · Tüm SPL / Token-2022 tokenleri, tetikleyiciler ve botlar
AI & Tasks · Autonomous task execution under spend caps	ИИ и задачи · Автономное выполнение в рамках лимитов	IA y tareas · Ejecución autónoma bajo límites de gasto	AI 与任务 · 在消费上限内自主执行任务	AI 및 작업 · 지출 한도 내 자율 작업 실행	YZ ve Görevler · Harcama sınırları altında otonom görev yürütme
Cold storage · Manual approval only & auto-sweep target	Холодное хранение · Только ручное подтверждение и цель авто-перевода	Almacenamiento frío · Solo aprobación manual y destino de barrido	冷存储 · 仅限手动审批并可作为自动归集目标	콜드 스토리지 · 수동 승인 전용 및 자동 스윕 대상	Soğuk depolama · Yalnızca manuel onay ve otomatik süpürme hedefi
Simulation Preview	Предпросмотр симуляции	Vista previa de simulación	模拟预览	시뮬레이션 미리보기	Simülasyon Önizlemesi
Fased fee	Комиссия Fased	Comisión Fased	Fased 费用	Fased 수수료	Fased ücreti
MEV protection	Защита от MEV	Protección MEV	MEV 保护	MEV 보호	MEV koruması
RWAs	RWA акции	RWAs	RWA 股票	RWA 주식	RWA'lar
Ladder	Лесенка	Escalera	阶梯单	래더	Merdiven
BTC-Gate	BTC-фильтр	Filtro BTC	BTC 条件	BTC 조건	BTC-Eşik
Ejector	Экстренный выход	Salida rápida	紧急逃生	긴급 탈출	Acil Çıkış
Enter valid ladder rung prices and % totaling ≤ 100%	Введите корректные цены и доли (сумма ≤ 100%)	Ingresa precios y porcentajes válidos (total ≤ 100%)	请输入有效的阶梯价格且总比例 ≤ 100%	유효한 래더 가격과 합계 100% 이하 비율을 입력하세요	Toplamı ≤ %100 olacak şekilde geçerli merdiven kademe fiyatları ve % girin
Enter valid lower and upper grid prices	Введите корректные границы сетки	Ingresa límites inferior y superior válidos	请输入有效的网格上下限价格	유효한 그리드 하한 및 상한 가격을 입력하세요	Geçerli alt ve üst ızgara fiyatları girin
Grid levels must be between 3 and 20	Количество уровней сетки: от 3 до 20	Los niveles deben estar entre 3 y 20	网格层数须在 3 到 20 之间	그리드 단계는 3~20 사이여야 합니다	Izgara seviyeleri 3 ile 20 arasında olmalıdır
Enter both token target and BTC gate price	Введите цель токена и цену фильтра BTC	Ingresa el objetivo del token y el precio BTC	请输入代币目标价和 BTC 触发价	토큰 목표가와 BTC 기준가를 모두 입력하세요	Hem token hedefini hem de BTC eşik fiyatını girin
Jitter (%)	Разброс (%)	Variación (%)	随机抖动 (%)	지터 (%)	Sapma (%)
Max impact (bps)	Макс. проскальз. (bps)	Impacto máx. (bps)	最大滑点冲击 (bps)	최대 가격 충격 (bps)	Maks. fiyat etkisi (bps)
Rung 1 (USD)	Шаг 1 (USD)	Nivel 1 (USD)	第 1 档 (USD)	1단계 (USD)	Kademe 1 (USD)
Size 1 (%)	Доля 1 (%)	Tamaño 1 (%)	第 1 档 (%)	비중 1 (%)	Boyut 1 (%)
Rung 2 (USD)	Шаг 2 (USD)	Nivel 2 (USD)	第 2 档 (USD)	2단계 (USD)	Kademe 2 (USD)
Size 2 (%)	Доля 2 (%)	Tamaño 2 (%)	第 2 档 (%)	비중 2 (%)	Boyut 2 (%)
Move stop to breakeven after Rung 1	Перенести стоп в безубыток после шага 1	Mover stop a equilibrio tras nivel 1	第 1 档成交后止损移至保本	1단계 체결 후 손절가를 본전으로 이동	Kademe 1'den sonra stopu başabaşa çek
Lower bound (USD)	Нижняя граница (USD)	Límite inferior (USD)	下限价格 (USD)	하한가 (USD)	Alt sınır (USD)
Upper bound (USD)	Верхняя граница (USD)	Límite superior (USD)	上限价格 (USD)	상한가 (USD)	Üst sınır (USD)
Token target (USD)	Цель токена (USD)	Objetivo del token (USD)	代币目标价 (USD)	토큰 목표가 (USD)	Token hedefi (USD)
BTC gate	Условие BTC	Condición BTC	BTC 条件	BTC 조건	BTC eşiği
BTC ≥	BTC ≥	BTC ≥	BTC ≥	BTC ≥	BTC ≥
BTC ≤	BTC ≤	BTC ≤	BTC ≤	BTC ≤	BTC ≤
BTC price (USD)	Цена BTC (USD)	Precio BTC (USD)	BTC 价格 (USD)	BTC 가격 (USD)	BTC fiyatı (USD)
LP drop (%)	Падение ликвидн. (%)	Caída de LP (%)	流动性下跌 (%)	유동성 급락 (%)	LP düşüşü (%)
Flash dump (%)	Резкий обвал (%)	Caída brusca (%)	闪崩跌幅 (%)	급락 폭 (%)	Ani düşüş (%)
Exit immediately on freeze authority or Shield flag	Выходить при заморозке или флаге Shield	Salir ante congelación o alerta Shield	检测到冻结权限或 Shield 风险时立即退出	동결 권한 또는 Shield 경고 시 즉시 탈출	Dondurma yetkisi veya Shield uyarısında hemen çık
Arm ladder order	Активировать лесенку	Activar escalera	启用阶梯单	래더 주문 설정	Merdiven emrini kur
Start TWAP iceberg	Запустить TWAP	Iniciar TWAP iceberg	启动 TWAP 冰山单	TWAP 분할 주문 시작	TWAP buzdağı başlat
Start spot grid	Запустить сетку	Iniciar grid spot	启动现货网格	현물 그리드 시작	Spot ızgara başlat
Arm BTC-gated order	Активировать BTC-ордер	Activar orden con filtro BTC	启用 BTC 条件单	BTC 조건부 주문 설정	BTC eşikli emri kur
Arm emergency ejector	Включить защиту от слива	Activar salida de emergencia	启用紧急逃生单	긴급 탈출 설정	Acil çıkışı kur
API passphrase	Кодовая фраза API	Frase de paso de API	API 口令	API 패스프레이즈	API parolası
API passphrase (optional)	Кодовая фраза API (необязательно)	Frase de paso de API (opcional)	API 口令（可选）	API 패스프레이즈(선택)	API parolası (isteğe bağlı)
Partner	Партнёр	Socio	合作伙伴	파트너	İş ortağı
Partner routing	Партнёрская маршрутизация	Enrutamiento de socios	合作伙伴路由	파트너 라우팅	İş ortağı yönlendirmesi
Catalyst details	Детали катализатора	Detalles del catalizador	催化剂详情	촉매 상세	Katalizör detayları
Open in News	Открыть в Новостях	Abrir en Noticias	在新闻中打开	뉴스에서 열기	Haberler'de aç
Create Task	Создать задачу	Crear tarea	创建任务	작업 생성	Görev Oluştur
Fill limit price	Подставить лимитную цену	Rellenar precio límite	填充限价	지정가 입력	Limit fiyatını doldur
Learning	Обучение	Aprendizaje	学习	학습	Öğrenme
Node traces	Трассировка узлов	Trazas de nodos	节点追踪	노드 추적	Düğüm izleri
Failed to update task	Не удалось обновить задачу	Error al actualizar la tarea	更新任务失败	작업 업데이트 실패	Görev güncellenemedi
Reflection failed	Ошибка анализа обучения	Error al evaluar reflexión	反思评估失败	리플렉션 평가 실패	Değerlendirme başarısız
Revision approval refused	Утверждение версии отклонено	Aprobación de revisión rechazada	版本批准被拒绝	버전 승인이 거부되었습니다	Revizyon onayı reddedildi
Failed to reject revision	Не удалось отклонить версию	Error al rechazar la revisión	拒绝版本失败	버전 거절 실패	Revizyon reddedilemedi
Failed to rollback revision	Не удалось откатить версию	Error al revertir la revisión	回滚版本失败	버전 롤백 실패	Revizyon geri alınamadı
Approve revision	Утвердить версию	Aprobar revisión	批准版本	버전 승인	Revizyonu onayla
Cycles are not allowed in workflow graphs.	Циклы в графе сценария не допускаются.	No se permiten ciclos en los grafos de flujo.	工作流图中不允许存在循环。	워크플로 그래프에서는 순환을 허용하지 않습니다.	İş akışı grafiklerinde döngülere izin verilmez.
Failed to save workflow graph	Не удалось сохранить граф сценария	Error al guardar el grafo de flujo	保存工作流图失败	워크플로 그래프 저장 실패	İş akışı grafiği kaydedilemedi
Visual Flow Canvas	Визуальный редактор потока	Lienzo visual de flujo	可视化流程画布	비주얼 플로우 캔버스	Görsel Akış Tuvali
nodes	узлов	nodos	个节点	개 노드	düğüm
wires	связей	conexiones	条连线	개 연결	bağlantı
Unsaved	Не сохранено	Sin guardar	未保存	저장 안 됨	Kaydedilmemiş
Add Node	Добавить узел	Añadir nodo	添加节点	노드 추가	Düğüm Ekle
Node palette	Палитра узлов	Paleta de nodos	节点面板	노드 팔레트	Düğüm paleti
Auto-layout	Авторазметка	Diseño automático	自动布局	자동 정렬	Otomatik yerleşim
Zoom	Масштаб	Zoom	缩放	확대/축소	Yakınlaştır
Zoom out	Уменьшить	Alejar	缩小	축소	Uzaklaştır
Zoom in	Увеличить	Acercar	放大	확대	Yakınlaştır
Saving...	Сохранение...	Guardando...	正在保存...	저장 중...	Kaydediliyor...
Save Graph	Сохранить граф	Guardar grafo	保存流程	그래프 저장	Grafiği Kaydet
Run Flow	Запустить поток	Ejecutar flujo	运行流程	플로우 실행	Akışı Çalıştır
Connect output	Соединить выход	Conectar salida	连接输出	출력 연결	Çıkışı bağla
Node settings	Параметры узла	Ajustes del nodo	节点设置	노드 설정	Düğüm ayarları
Subtype	Подтип	Subtipo	子类型	하위 유형	Alt tür
Connect to	Соединить с	Conectar con	连接到	연결 대상	Şuna bağla:
Select target node	Выберите целевой узел	Selecciona un nodo destino	选择目标节点	대상 노드 선택	Hedef düğümü seç
Remove node	Удалить узел	Eliminar nodo	删除节点	노드 삭제	Düğümü kaldır
Close inspector	Закрыть инспектор	Cerrar inspector	关闭检查器	검사기 닫기	Denetçiyi kapat
Edge settings	Параметры связи	Ajustes de conexión	连线设置	연결 설정	Kenar ayarları
Edge condition	Условие перехода	Condición de conexión	连线条件	연결 조건	Kenar koşulu
Delete wire	Удалить связь	Eliminar conexión	删除连线	연결 삭제	Bağlantıyı sil
Self-learning	Самообучение	Autoaprendizaje	自我学习	자가 학습	Kendi kendine öğrenme
Cadence	Периодичность	Cadencia	评估周期	평가 주기	Sıklık
Every 3 runs	Каждые 3 запуска	Cada 3 ejecuciones	每 3 次运行	3회 실행마다	Her 3 çalıştırmada
Every 5 runs	Каждые 5 запусков	Cada 5 ejecuciones	每 5 次运行	5회 실행마다	Her 5 çalıştırmada
Every 10 runs	Каждые 10 запусков	Cada 10 ejecuciones	每 10 次运行	10회 실행마다	Her 10 çalıştırmada
Auto-promote	Автоприменение	Promoción automática	自动生效	자동 적용	Otomatik yükselt
Auto-promote requires Automatic approval on untainted tasks	Автоприменение доступно только для автоматических задач без внешних входов	La promoción automática requiere aprobación automática en tareas limpias	自动生效仅适用于无外部污染的自动审批任务	자동 적용은 외부 입력이 없는 자동 승인 작업에서만 사용할 수 있습니다	Otomatik yükseltme, temiz görevlerde Otomatik onay gerektirir
Evaluating...	Оценка...	Evaluando...	评估中...	평가 중...	Değerlendiriliyor...
Reflect now	Оценить сейчас	Evaluar ahora	立即反思	지금 평가	Şimdi değerlendir
Active version	Активная версия	Versión activa	当前版本	활성 버전	Aktif sürüm
Runs evaluated	Оценено запусков	Ejecuciones evaluadas	已评估运行	평가된 실행	Değerlendirilen çalıştırmalar
Gross PnL	Валовый PnL	PnL bruto	毛盈亏	총손익	Brüt K/Z
Gross results excluded from totals	Результаты без учёта комиссий исключены из итогов	Resultados brutos excluidos de los totales	合计不含未扣手续费的盈亏	수수료 차감 전 손익은 합계에서 제외	Brüt sonuçlar toplamlara dahil değil
Net PnL	Чистый PnL	PnL neto	净盈亏	순손익	Net K/Z
Diagnosis	Диагностика	Diagnóstico	诊断	진단	Teşhis
Recommendation	Рекомендация	Recomendación	建议	권장 사항	Öneri
Avg slippage	Ср. проскальзывание	Deslizamiento medio	平均滑点	평균 슬리피지	Ort. kayma
No reflections yet. Run the task and click Reflect now to evaluate performance.	Оценок пока нет. Запустите задачу и нажмите «Оценить сейчас».	Aún no hay evaluaciones. Ejecuta la tarea y pulsa Evaluar ahora.	暂无反思记录。运行任务后点击“立即反思”评估表现。	아직 평가 기록이 없습니다. 작업을 실행한 뒤 지금 평가를 누르세요.	Henüz değerlendirme yok. Görevi çalıştırıp Şimdi değerlendir'e tıklayın.
Revisions & Validation	Версии и валидация	Revisiones y validación	版本与验证	버전 및 검증	Revizyonlar ve Doğrulama
No proposed revisions yet.	Предложенных версий пока нет.	Aún no hay revisiones propuestas.	暂无待审版本。	제안된 버전이 아직 없습니다.	Henüz önerilen revizyon yok.
WEN OOS PASS	WEN OOS пройден	WEN OOS aprobado	WEN 样本外通过	WEN OOS 통과	WEN OOS GEÇTİ
4-Gate PASS	4-Gate пройден	4-Gate aprobado	4-Gate 通过	4-Gate 통과	4-Kapı GEÇTİ
Rollback	Откатить	Revertir	回滚	롤백	Geri al
Learned Lessons	Усвоенные уроки	Lecciones aprendidas	经验教训	학습된 교훈	Öğrenilen Dersler
No lessons recorded yet.	Уроки ещё не записаны.	Aún no hay lecciones registradas.	暂无经验记录。	기록된 교훈이 아직 없습니다.	Henüz kaydedilmiş ders yok.
Data	Данные	Datos	数据	데이터	Veri
Logic	Логика	Lógica	逻辑	로직	Mantık
Outputs	Выходы	Salidas	输出	출력	Çıktılar
Interval Trigger	Интервальный триггер	Disparador por intervalo	定时触发器	주기 트리거	Aralık Tetikleyicisi
Event Bus Trigger	Событийный триггер	Disparador de eventos	事件总线触发器	이벤트 버스 트리거	Olay Veriyolu Tetikleyicisi
Market Candles	Свечи рынка	Velas de mercado	市场 K 线	시장 캔들	Piyasa Mumları
WorldIntel Feed	Лента WorldIntel	Fuente WorldIntel	WorldIntel 情报源	WorldIntel 피드	WorldIntel Akışı
WEN Round Feed	Лента раундов WEN	Fuente de rondas WEN	WEN 回合数据	WEN 라운드 피드	WEN Tur Akışı
Signal Filter	Фильтр сигналов	Filtro de señales	信号过滤	신호 필터	Sinyal Filtresi
AI Governor	ИИ-контролёр	Gobernador IA	AI 决策节点	AI 거버너	YZ Yöneticisi
Trade Order	Торговый ордер	Orden de trading	交易下单	거래 주문	İşlem Emri
Dispatch Alert	Отправить алерт	Enviar alerta	发送告警	알림 전송	Uyarı Gönder
Self-Learn & Validate	Обучение и проверка	Autoaprender y validar	自学习与验证	자가 학습 및 검증	Kendi Öğren ve Doğrula
Condition	Условие	Condición	条件	조건	Koşul
Reflect	Рефлексия	Reflexionar	反思	리플렉션	Değerlendir
Proposed	Предложена	Propuesta	已提议	제안됨	Önerilen
Rolled back	Откачена	Revertida	已回滚	롤백됨	Geri alındı
Superseded	Заменена	Reemplazada	已替代	대체됨	Geçersiz kılındı
Cloud & API	Облако и API	Nube y API	云端与 API	클라우드 및 API	Bulut ve API
Failed to load cloud settings	Не удалось загрузить облачные настройки	Error al cargar los ajustes de nube	加载云端设置失败	클라우드 설정을 불러오지 못했습니다	Bulut ayarları yüklenemedi
Cloud service settings saved.	Настройки облачных сервисов сохранены.	Ajustes de servicios en la nube guardados.	云服务设置已保存。	클라우드 서비스 설정이 저장되었습니다.	Bulut hizmeti ayarları kaydedildi.
Failed to save cloud settings	Не удалось сохранить облачные настройки	Error al guardar los ajustes de nube	保存云端设置失败	클라우드 설정을 저장하지 못했습니다	Bulut ayarları kaydedilemedi
tasks synced	задач синхронизировано	tareas sincronizadas	项任务已同步	개 작업 동기화됨	görev eşitlendi
Staged locally	Подготовлено локально	Preparado localmente	已本地暂存	로컬 준비됨	Yerelde hazırlandı
Signed entitlement activated.	Подписанный тариф активирован.	Suscripción firmada activada.	已激活签名订阅凭证。	서명된 권한 토큰이 활성화되었습니다.	İmzalı hak etkinleştirildi.
Invalid entitlement token	Недействительный токен подписки	Token de suscripción no válido	无效的订阅凭证	유효하지 않은 권한 토큰입니다	Geçersiz hak tokeni
Reverted to Free Self-Hosted.	Возвращён бесплатный локальный тариф.	Se volvió al plan gratuito local.	已恢复为免费自托管版。	무료 셀프 호스팅 플랜으로 되돌렸습니다.	Ücretsiz Kendi Barındırmaya döndürüldü.
Failed to clear entitlement	Не удалось сбросить подписку	Error al borrar la suscripción	清除订阅凭证失败	권한 토큰 초기화 실패	Hak temizlenemedi
Developer API Key	API-ключ разработчика	Clave API de desarrollador	开发者 API 密钥	개발자 API 키	Geliştirici API Anahtarı
Failed to create API key	Не удалось создать API-ключ	Error al crear la clave API	创建 API 密钥失败	API 키 생성 실패	API anahtarı oluşturulamadı
Failed to revoke API key	Не удалось отозвать API-ключ	Error al revocar la clave API	吊销 API 密钥失败	API 키 폐기 실패	API anahtarı iptal edilemedi
Plan & Fee Tier	Тариф и уровень комиссий	Plan y nivel de comisiones	套餐与费率等级	플랜 및 수수료 등급	Plan ve Ücret Kademesi
Solana swap fee	Комиссия свопа Solana	Comisión de swap Solana	Solana 兑换费率	Solana 스왑 수수료	Solana takas ücreti
Hyperliquid fee	Комиссия Hyperliquid	Comisión de Hyperliquid	Hyperliquid 费率	Hyperliquid 수수료	Hyperliquid ücreti
WEN Mining fee	Комиссия майнинга WEN	Comisión de minería WEN	WEN 挖矿费率	WEN 마이닝 수수료	WEN Madencilik ücreti
Payment rails	Способы оплаты	Métodos de pago	支付方式	결제 수단	Ödeme kanalları
Activate entitlement token	Активировать токен подписки	Activar token de suscripción	激活订阅凭证	권한 토큰 활성화	Hak tokenini etkinleştir
Revert to Free	Вернуться на Free	Volver a Gratis	恢复免费版	무료 플랜으로 전환	Ücretsiz'e dön
Signed entitlement JSON	Подписанный JSON подписки	JSON de suscripción firmado	签名订阅凭证 JSON	서명된 권한 JSON	İmzalı hak JSON'u
Verify & activate	Проверить и активировать	Verificar y activar	验证并激活	검증 및 활성화	Doğrula ve etkinleştir
Zero secrets	Без ключей	Sin secretos	零密钥导出	시크릿 미포함	Sıfır gizli veri
Managed Fast-Lane RPC	Управляемый быстрый RPC	RPC rápido gestionado	托管高速 RPC	관리형 고속 RPC	Yönetilen Hızlı Hat RPC
Curated News Stream	Курируемая лента новостей	Flujo de noticias curado	精选新闻情报流	큐레이션 뉴스 스트림	Seçilmiş Haber Akışı
Hosted MCP API	Облачный MCP API	API MCP alojada	托管 MCP API	호스팅 MCP API	Barındırılan MCP API
API endpoint	Адрес API	Endpoint de API	API 端点	API 엔드포인트	API uç noktası
MEV relay	MEV-ретранслятор	Relay MEV	MEV 中继	MEV 릴레이	MEV aktarıcısı
Cloud region	Регион облака	Región de nube	云区域	클라우드 리전	Bulut bölgesi
Developer REST & Hosted MCP Keys	Ключи REST и облачного MCP API	Claves REST y MCP alojado	开发者 REST 与托管 MCP 密钥	개발자 REST 및 호스팅 MCP 키	Geliştirici REST ve Barındırılan MCP Anahtarları
API key label	Название API-ключа	Etiqueta de clave API	API 密钥名称	API 키 이름	API anahtarı etiketi
Key scope	Права ключа	Alcance de clave	密钥权限	키 권한	Anahtar kapsamı
Monthly call limit	Месячный лимит вызовов	Límite mensual de llamadas	每月调用上限	월간 호출 한도	Aylık çağrı limiti
Create API key	Создать API-ключ	Crear clave API	创建 API 密钥	API 키 생성	API anahtarı oluştur
No developer API keys issued yet.	API-ключи разработчика ещё не созданы.	Aún no se han emitido claves API.	尚未签发开发者 API 密钥。	발급된 개발자 API 키가 없습니다.	Henüz geliştirici API anahtarı oluşturulmadı.
Hub Marketplace	Маркетплейс Hub	Mercado Hub	Hub 市场	Hub 마켓플레이스	Hub Pazarı
No signed Hub packages available yet.	Подписанных пакетов Hub пока нет.	Aún no hay paquetes Hub firmados.	暂无已签名的 Hub 包。	서명된 Hub 패키지가 아직 없습니다.	Henüz imzalı Hub paketi yok.
Ed25519	Ed25519	Ed25519	Ed25519	Ed25519	Ed25519
Self-signed	Самоподписанный	Autofirmado	自签名	자체 서명	Kendinden imzalı
4-Gate	4-Gate	4-Gate	4-Gate	4-Gate	4-Kapı
4-Gate · Signed	4-Gate · Подписано	4-Gate · Firmado	4-Gate · 已签名	4-Gate · 서명됨	4-Kapı · İmzalı
Reinstall	Переустановить	Reinstalar	重新安装	재설치	Yeniden kur
Install	Установить	Instalar	安装	설치	Kur
Publish to Hub	Опубликовать в Hub	Publicar en Hub	发布到 Hub	Hub에 게시	Hub'a yayınla
Failed to install Hub package	Не удалось установить пакет Hub	Error al instalar el paquete Hub	安装 Hub 包失败	Hub 패키지 설치 실패	Hub paketi kurulamadı
Published to Hub	Опубликовано в Hub	Publicado en Hub	已发布到 Hub	Hub에 게시됨	Hub'a yayınlandı
Failed to publish to Hub	Не удалось опубликовать в Hub	Error al publicar en Hub	发布到 Hub 失败	Hub 게시 실패	Hub'a yayınlanamadı
Free Self-Hosted	Бесплатный локальный	Gratis autoalojado	免费自托管	무료 셀프 호스팅	Ücretsiz Kendi Barındırma
WENSAT Staker	Стейкер WENSAT	Staker de WENSAT	WENSAT 质押者	WENSAT 스테이커	WENSAT Staker
Pro	Pro	Pro	Pro	Pro	Pro
Business	Бизнес	Empresa	商业版	비즈니스	Business
Enterprise	Корпоративный	Enterprise	企业版	엔터프라이즈	Enterprise
Visual Flow	Визуальный поток	Flujo visual	可视化流程	비주얼 플로우	Görsel Akış
WEN Curve	Кривая WEN	Curva WEN	WEN 曲线	WEN 커브	WEN Eğrisi
Blueprint	Схема	Plano	蓝图	블루프린트	Plan
Skill	Навык	Habilidad	技能	스킬	Beceri
Free	Бесплатно	Gratis	免费	무료	Ücretsiz
Orderflow layers	Слои потока ордеров	Capas de flujo de órdenes	订单流图层	오더플로우 레이어	Emir akışı katmanları
Heatmap	Тепловая карта	Mapa de calor	热力图	히트맵	Isı Haritası
TPO Profile	Профиль TPO	Perfil TPO	TPO 轮廓	TPO 프로필	TPO Profili
Liquidations	Ликвидации	Liquidaciones	爆仓	청산	Tasfiye Verileri
Composite Flow	Сводный поток	Flujo compuesto	综合资金流	통합 오더플로우	Bileşik Akış
Composite	Сводный	Compuesto	综合	통합	Bileşik
Total OI	Общий OI	OI total	总持仓量	총 미결제약정	Toplam Açık Pozisyon
Composite CVD	Сводный CVD	CVD compuesto	综合 CVD	통합 CVD	Bileşik CVD
Geo-blocked	Гео-блок	Bloqueado por región	地区受限	지역 차단	Coğrafi engelli
Active venues	Активные площадки	Mercados activos	活跃交易所	활성 거래소	Aktif platformlar
Perp Data Archiver	Локальный архиватор перп-данных	Archivador de datos perps	永续合约归档器	무기한 데이터 아카이버	Vadeli Veri Arşivleyici
Record 24/7	Запись 24/7	Grabar 24/7	24/7 持续记录	24/7 기록	7/24 Kaydet
Retention (days)	Хранение (дни)	Retención (días)	保留天数	보관 기간(일)	Saklama süresi (gün)
Max disk (MB)	Лимит диска (МБ)	Disco máx. (MB)	磁盘上限 (MB)	최대 디스크(MB)	Maks. disk (MB)
Snapshot (s)	Снимок (с)	Captura (s)	快照间隔(秒)	스냅샷(초)	Anlık görüntü (sn)
Prune now	Очистить	Purgar ahora	立即清理	지금 정리	Şimdi temizle
Partitions	Разделы	Particiones	分区	파티션	Bölümler
Disk	Диск	Disco	磁盘	디스크	Disk
L2 Book	Стакан L2	Libro L2	L2 盘口	L2 호가창	L2 Defter
Derivatives	Деривативы	Derivados	衍生品	파생상품	Türevler
Local API	Локальный API	API local	本地 API	로컬 API	Yerel API
Cross-Exchange Composite	Межбиржевой свод	Compuesto multi-bolsa	跨交易所综合流	교차 거래소 통합	Borsalar Arası Bileşik
Liquidation Feed	Лента ликвидаций	Flujo de liquidaciones	爆仓数据流	청산 피드	Tasfiye Akışı
Claim Fees	Забрать комиссии	Reclamar comisiones	领取手续费	수수료 수령	Ücretleri Talep Et
Unsigned tx (base64)	Неподписанная tx (base64)	Tx sin firmar (base64)	未签名交易 (base64)	미서명 tx (base64)	İmzasız işlem (base64)
Prepare & Sign	Подготовить и подписать	Preparar y firmar	准备并签名	준비 및 서명	Hazırla ve İmzala
Sign & Broadcast	Подписать и отправить	Firmar y transmitir	签名并广播	서명 및 브로드캐스트	İmzala ve Yayınla
Signed Webhook	Подписанный вебхук	Webhook firmado	已签名 Webhook	서명된 웹훅	İmzalı Webhook
Telegram Chat ID	ID чата Telegram	ID de chat de Telegram	Telegram 聊天 ID	텔레그램 채팅 ID	Telegram Sohbet Kimliği
Min News Urgency (%)	Мин. срочность новостей (%)	Urgencia mín. de noticias (%)	最低新闻紧急度 (%)	최소 뉴스 긴급도(%)	Min. Haber Aciliyeti (%)
Save Alert	Сохранить алерт	Guardar alerta	保存提醒	알림 저장	Uyarıyı Kaydet
Send Test Alert	Отправить тест	Enviar prueba	发送测试提醒	테스트 알림 전송	Test Uyarısı Gönder
Wake-up alert saved.	Уведомление сохранено.	Alerta guardada.	唤醒通知已保存。	웨이크업 알림이 저장되었습니다.	Uyandırma uyarısı kaydedildi.
Failed to save wake-up alert	Не удалось сохранить уведомление	Error al guardar la alerta	保存唤醒通知失败	웨이크업 알림 저장 실패	Uyandırma uyarısı kaydedilemedi
Test alert delivered	Тестовое уведомление доставлено	Alerta de prueba entregada	测试通知已送达	테스트 알림이 전송되었습니다	Test uyarısı iletildi
Test alert returned	Ответ тестового уведомления	Respuesta de alerta de prueba	测试通知返回	테스트 알림 응답	Test uyarısı yanıt verdi
Wake-up test alert failed	Ошибка тестового уведомления	Error en la alerta de prueba	测试通知失败	테스트 알림 실패	Uyandırma test uyarısı başarısız
Recent Cron ticks	Последние тики Cron	Últimos ticks de Cron	近期 Cron 周期	최근 Cron 틱	Son Cron tetiklemeleri
Live Hub Catalog	Живой каталог Hub	Catálogo en vivo del Hub	实时 Hub 目录	실시간 Hub 카탈로그	Canlı Hub Kataloğu
Sync Live Hub	Синхронизировать Hub	Sincronizar Hub en vivo	同步实时 Hub	실시간 Hub 동기화	Canlı Hub'ı Eşitle
Live Hub synced	Каталог Hub синхронизирован	Hub en vivo sincronizado	实时 Hub 已同步	실시간 Hub 동기화됨	Canlı Hub eşitlendi
Live Hub sync failed	Ошибка синхронизации Hub	Error al sincronizar el Hub	实时 Hub 同步失败	실시간 Hub 동기화 실패	Canlı Hub eşitlemesi başarısız
new	новых	nuevos	新增	신규	yeni
total	всего	en total	总计	전체	toplam
Channel	Канал	Canal	通道	채널	Kanal
Privacy & Zero Telemetry	Приватность и ноль телеметрии	Privacidad y cero telemetría	隐私与零遥测	개인정보 보호 및 제로 텔레메트리	Gizlilik ve Sıfır Telemetri
Local-first	Локально	Local primero	本地优先	로컬 우선	Önce yerel
Background telemetry	Фоновая телеметрия	Telemetría en segundo plano	后台遥测	백그라운드 텔레메트리	Arka plan telemetrisi
Off (0 beacons)	Выкл (0 маяков)	Desactivada (0 balizas)	关闭（0 追踪）	꺼짐 (비콘 0개)	Kapalı (0 işaretçi)
Market & task storage	Хранилище рынков и задач	Almacenamiento de mercado y tareas	市场与任务存储	시장 및 작업 저장소	Piyasa ve görev depolama
Local SQLite only	Только локальный SQLite	Solo SQLite local	仅本地 SQLite	로컬 SQLite 전용	Yalnızca yerel SQLite
Wallet custody	Хранение ключей	Custodia de billeteras	钱包托管	지갑 커스터디	Cüzdan saklaması
Isolated signer & OS keychain	Изолированный подписант и связка ключей ОС	Firmante aislado y llavero del SO	隔离签名器与系统钥匙串	격리 서명기 및 OS 키체인	İzole imzalayıcı ve işletim sistemi anahtarlığı
Cloud & News relays	Облачные и новостные релеи	Relés de nube y noticias	云端与新闻中继	클라우드 및 뉴스 릴레이	Bulut ve Haber aktarıcıları
Opt-in only	Только по выбору	Solo voluntario	仅限主动开启	선택 시에만 활성화	Yalnızca isteğe bağlı
Self-Hosted Local	Локальный режим	Autohospedado local	本地自托管	로컬 셀프 호스팅	Kendi Barındırdığın Yerel
Claim wallet	Кошелёк для подтверждения	Billetera para reclamar	领取钱包	청구 지갑	Cüzdanı sahiplen
Claim WENSAT Staker (50% off)	Подтвердить WENSAT Staker (-50%)	Reclamar WENSAT Staker (-50%)	领取 WENSAT 质押者（5折）	WENSAT 스테이커 청구 (50% 할인)	WENSAT Staker Al (%50 indirim)
Claim xFCOD Pro (0% fee)	Подтвердить xFCOD Pro (0% комиссии)	Reclamar xFCOD Pro (0% comisión)	领取 xFCOD Pro（0% 手续费）	xFCOD Pro 청구 (수수료 0%)	xFCOD Pro Al (%0 ücret)
Upgrade to Pro	Перейти на Pro	Actualizar a Pro	升级至 Pro	Pro로 업그레이드	Pro'ya Yükselt
Pay with Card (Pro)	Оплатить картой (Pro)	Pagar con tarjeta (Pro)	银行卡支付 (Pro)	카드 결제 (Pro)	Kartla Öde (Pro)
Pay with Card (Business)	Оплатить картой (Business)	Pagar con tarjeta (Business)	银行卡支付 (Business)	카드 결제 (Business)	Kartla Öde (Business)
Crypto rail	Крипто-сеть	Red cripto	加密支付通道	크립토 레일	Kripto ağı
Plan tier	Тариф	Nivel del plan	方案等级	플랜 등급	Plan kademesi
Transaction signature	Подпись транзакции	Firma de transacción	交易签名	트랜잭션 서명	İşlem imzası
Verify on-chain payment	Проверить платёж в сети	Verificar pago en cadena	验证链上支付	온체인 결제 검증	Zincir üstü ödemeyi doğrula
Create a Solana wallet first to sign an ownership proof.	Сначала создайте кошелёк Solana для подписи владения.	Crea primero una billetera de Solana para firmar la prueba.	请先创建 Solana 钱包以签署所有权证明。	소유권 증명을 서명하려면 먼저 Solana 지갑을 만드세요.	Sahiplik kanıtı imzalamak için önce bir Solana cüzdanı oluşturun.
Wallet tier verified and activated.	Уровень кошелька подтверждён и активирован.	Nivel de billetera verificado y activado.	钱包等级已验证并激活。	지갑 등급이 확인되어 활성화되었습니다.	Cüzdan kademesi doğrulandı ve etkinleştirildi.
Wallet ownership proof signed.	Подтверждение владения кошельком подписано.	Prueba de propiedad de billetera firmada.	钱包所有权证明已签署。	지갑 소유권 증명이 서명되었습니다.	Cüzdan sahiplik kanıtı imzalandı.
Wallet tier claim failed	Не удалось подтвердить уровень кошелька	Error al reclamar el nivel de billetera	钱包等级领取失败	지갑 등급 청구 실패	Cüzdan kademesi talebi başarısız
Stripe checkout opened in a new tab.	Оплата Stripe открыта в новой вкладке.	Checkout de Stripe abierto en una pestaña nueva.	已在新标签页打开 Stripe 结账页面。	새 탭에서 Stripe 결제가 열렸습니다.	Stripe ödeme sayfası yeni sekmede açıldı.
Stripe checkout session created.	Сессия оплаты Stripe создана.	Sesión de pago de Stripe creada.	Stripe 结账会话已创建。	Stripe 결제 세션이 생성되었습니다.	Stripe ödeme oturumu oluşturuldu.
Stripe checkout unavailable	Оплата Stripe недоступна	Checkout de Stripe no disponible	Stripe 结账不可用	Stripe 결제를 사용할 수 없습니다	Stripe ödeme kullanılamıyor
On-chain payment verified and tier activated.	Платёж в сети подтверждён, тариф активирован.	Pago en cadena verificado y plan activado.	链上支付已验证，方案已激活。	온체인 결제가 확인되어 플랜이 활성화되었습니다.	Zincir üstü ödeme doğrulandı ve kademe etkinleştirildi.
Crypto payment verification failed	Не удалось проверить крипто-платёж	Error al verificar el pago cripto	加密支付验证失败	암호화폐 결제 검증 실패	Kripto ödeme doğrulaması başarısız
Connect External Agent	Подключить внешний агент	Conectar agente externo	连接外部智能体	외부 에이전트 연결	Harici Ajan Bağla
Connect Agent	Подключить агент	Conectar agente	连接智能体	에이전트 연결	Ajan Bağla
Local MCP & /llms.txt	Локальный MCP и /llms.txt	MCP local y /llms.txt	本地 MCP 与 /llms.txt	로컬 MCP 및 /llms.txt	Yerel MCP ve /llms.txt
Test MCP	Проверить MCP	Probar MCP	测试 MCP	MCP 테스트	MCP Test Et
Testing	Проверка…	Probando…	测试中…	테스트 중…	Test ediliyor
MCP handshake check failed.	Ошибка проверки соединения MCP.	Error al comprobar la conexión MCP.	MCP 握手检查失败。	MCP 핸드셰이크 확인에 실패했습니다.	MCP el sıkışma kontrolü başarısız.
Scoped MCP Token	Ограниченный токен MCP	Token MCP con alcance	作用域 MCP 令牌	범위 지정 MCP 토큰	Kapsamlı MCP Tokeni
Zero custody signing	Без подписи кошельков	Sin firma de custodia	零托管签名权限	보관 지갑 서명 불가	Sıfır saklama imzası
Generate scoped token	Создать токен	Generar token	生成作用域令牌	범위 토큰 생성	Kapsamlı token oluştur
Rotate scoped token	Перевыпустить токен	Rotar token	重新生成令牌	토큰 재발급	Kapsamlı tokeni yenile
Failed to generate MCP token.	Не удалось создать токен MCP.	No se pudo generar el token MCP.	生成 MCP 令牌失败。	MCP 토큰 생성에 실패했습니다.	MCP tokeni oluşturulamadı.
Token injected below for one-time copy. Revoke anytime in Settings → Agents.	Токен подставлен ниже для однократного копирования. Отозвать можно в Настройки → Агенты.	Token insertado abajo para copia única. Revócalo cuando quieras en Ajustes → Agentes.	令牌已填入下方供一次性复制，可随时在「设置 → 智能体」中撤销。	일회성 복사용 토큰이 아래에 삽입되었습니다. 설정 → 에이전트에서 언제든 폐기할 수 있습니다.	Tek seferlik kopyalama için token aşağıya eklendi. İstediğiniz zaman Ayarlar → Ajanlar bölümünden iptal edebilirsiniz.
Local MCP Access	Локальный доступ MCP	Acceso MCP local	本地 MCP 访问	로컬 MCP 액세스	Yerel MCP Erişimi
Failed to load MCP keys	Не удалось загрузить ключи MCP	No se pudieron cargar las claves MCP	加载 MCP 密钥失败	MCP 키를 불러오지 못했습니다	MCP anahtarları yüklenemedi
Client preset	Клиент	Cliente	客户端预设	클라이언트 프리셋	İstemci ön ayarı
One-Sentence	Одна фраза	Una frase	一句话连接	한 문장 프롬프트	Tek Cümle
Claude Code	Claude Code	Claude Code	Claude Code	Claude Code	Claude Code
Codex	Codex	Codex	Codex	Codex	Codex
Cursor / JSON	Cursor / JSON	Cursor / JSON	Cursor / JSON	Cursor / JSON	Cursor / JSON
REST / llms.txt	REST / llms.txt	REST / llms.txt	REST / llms.txt	REST / llms.txt	REST / llms.txt
Copy snippet	Копировать	Copiar fragmento	复制片段	스니펫 복사	Parçacığı kopyala
Paste into Claude Code, Cursor, Codex, or any MCP client. Runs 100% locally with zero telemetry.	Вставьте в Claude Code, Cursor, Codex или любой MCP-клиент. Работает на 100% локально с нулевой телеметрией.	Pégalo en Claude Code, Cursor, Codex o cualquier cliente MCP. Funciona 100% en local con cero telemetría.	粘贴到 Claude Code、Cursor、Codex 或任意 MCP 客户端。100% 本地运行，绝对零遥测。	Claude Code, Cursor, Codex 또는 MCP 클라이언트에 붙여넣으세요. 텔레메트리 제로로 100% 로컬에서 실행됩니다.	Claude Code, Cursor, Codex veya herhangi bir MCP istemcisine yapıştırın. Sıfır telemetri ile %100 yerel çalışır.
Call Wall	Call Wall	Muro Call	看涨墙	콜 월	Alım Duvarı
Put Wall	Put Wall	Muro Put	看跌墙	풋 월	Satım Duvarı
Gamma Flip	Gamma Flip	Giro Gamma	Gamma 翻转位	감마 플립	Gamma Dönüşü
Max Pain	Max Pain	Dolor máx.	最大痛点	맥스 페인	Maks. Acı
ATM IV / Skew	ATM IV / Скью	IV ATM / Sesgo	平值 IV / 偏度	ATM IV / 스큐	ATM IV / Çarpıklık
Implied Move	Ожидаемый ход	Movimiento implícito	隐含波动幅度	내재 변동폭	Zımni Hareket
Prefill limit price in ticket	Подставить лимитную цену в тикет	Rellenar precio límite en la boleta	填入限价至下单面板	티켓에 지정가 자동 입력	Bilette limit fiyatını otomatik doldur
IV Term Structure	Кривая IV по срокам	Estructura temporal IV	IV 期限结构	IV 기간 구조	IV Vade Yapısı
Enter a Solana RPC URL first.	Сначала введите URL Solana RPC.	Introduce primero una URL de Solana RPC.	请先输入 Solana RPC URL。	먼저 Solana RPC URL을 입력하세요.	Önce bir Solana RPC URL'si girin.
Saved Solana RPC endpoint.	Конечная точка Solana RPC сохранена.	Endpoint de Solana RPC guardado.	已保存 Solana RPC 节点。	Solana RPC 엔드포인트를 저장했습니다.	Solana RPC uç noktası kaydedildi.
Signer vault unlocked.	Хранилище подписанта разблокировано.	Bóveda del firmante desbloqueada.	签名器保管库已解锁。	서명자 금고 잠금이 해제되었습니다.	İmzalayıcı kasası kilidi açıldı.
Session Auto-Lock	Автоблокировка сессии	Bloqueo automático de sesión	会话自动锁定	세션 자동 잠금	Oturum Otomatik Kilidi
Never	Никогда	Nunca	永不	안 함	Hiçbir zaman
Session auto-lock: Never	Автоблокировка сессии: Никогда	Bloqueo automático de sesión: Nunca	会话自动锁定：永不	세션 자동 잠금: 안 함	Oturum otomatik kilidi: Hiçbir zaman
Locks the browser UI only. Background mining, auto-reveal, auto-claim, and tasks keep running.	Блокирует только интерфейс браузера. Фоновый майнинг, авто-раскрытие, авто-клейм и задачи продолжают работать.	Solo bloquea la interfaz del navegador. La minería, revelación automática, reclamos y tareas en segundo plano siguen ejecutándose.	仅锁定浏览器界面。后台挖矿、自动揭示、自动领取和任务将继续运行。	브라우저 UI만 잠급니다. 백그라운드 채굴, 자동 공개, 자동 청구 및 작업은 계속 실행됩니다.	Yalnızca tarayıcı arayüzünü kilitler. Arka planda madencilik, otomatik açıklama, otomatik toplama ve görevler çalışmaya devam eder.
Security alerts	Оповещения безопасности	Alertas de seguridad	安全警报	보안 알림	Güvenlik uyarıları
Breaking alerts	Срочные новости	Alertas de última hora	突发新闻提醒	속보 알림	Son dakika uyarıları
Workspace alerts	Уведомления разделов	Alertas del espacio	工作区通知	작업 공간 알림	Çalışma alanı uyarıları
Inspect	Проверить	Inspeccionar	检查	확인	İncele
Do not disturb	Не беспокоить	No molestar	勿扰模式	방해 금지	Rahatsız etmeyin
Resume notifications	Возобновить уведомления	Reanudar notificaciones	恢复通知	알림 재개	Bildirimleri sürdür
Notification filter	Фильтр уведомлений	Filtro de notificaciones	通知筛选	알림 필터	Bildirim filtresi
Global alert controls	Общие настройки уведомлений	Controles globales de alertas	全局通知设置	전역 알림 제어	Genel bildirim kontrolleri
Sound mode	Режим звука	Modo de sonido	声音模式	사운드 모드	Ses modu
All cues	Все звуки	Todos los sonidos	所有提示音	모든 신호음	Tüm sesler
Key alerts	Только важные	Alertas clave	仅重要提醒	주요 알림만	Önemli uyarılar
Test chime	Тест звука	Probar sonido	测试提示音	사운드 테스트	Sesi test et
Max simultaneous toasts	Максимум тостов	Máximo de avisos simultáneos	最大同时提示数	최대 동시 알림 수	Maks. eşzamanlı bildirim
Auto-dismiss	Автоскрытие	Cierre automático	自动关闭	자동 닫기	Otomatik kapanma
Engines & services	Движки и сервисы	Motores y servicios	引擎与服务	엔진 및 서비스	Motorlar ve hizmetler
In-app overlay	Оверлей в приложении	Aviso en la app	应用内弹窗	앱 내 오버레이	Uygulama içi pencere
Alert style	Стиль уведомлений	Estilo de alerta	通知样式	알림 스타일	Uyarı stili
Toast	Тост	Toast	气泡提示	토스트	Kayan bildirim
Top ticker	Верхняя строка	Cinta superior	顶部快讯栏	상단 티커	Üst şerit
Compact pill	Компактный бейдж	Píldora compacta	紧凑胶囊	컴팩트 필	Kompakt etiket
Action card	Карточка действия	Tarjeta de acción	操作卡片	작업 카드	Eylem kartı
Banner	Баннер	Banner	横幅	배너	Başlık bandı
Inbox only	Только в список	Solo bandeja	仅收件箱	받은편지함만	Yalnızca gelen kutusu
Event filters	Фильтры событий	Filtros de eventos	事件筛选	이벤트 필터	Olay filtreleri
Only when unfocused	Только вне фокуса	Solo sin foco	仅在后台窗口时	비활성 창일 때만	Yalnızca odak dışıyken
Connection restored	Соединение восстановлено	Conexión restablecida	连接已恢复	연결 복구됨	Bağlantı yeniden kuruldu
Check your network connection.	Проверьте подключение к сети.	Comprueba tu conexión de red.	请检查网络连接。	네트워크 연결을 확인하세요.	Ağ bağlantınızı kontrol edin.
Wallet alert	Оповещение кошелька	Alerta de billetera	钱包警报	지갑 알림	Cüzdan uyarısı
Round commits	Ставки в раунде	Envíos de ronda	回合提交	라운드 제출	Tur gönderimleri
Wins & settlements	Выигрыши и расчёты	Ganancias y liquidaciones	中奖与结算	수익 및 정산	Kazançlar ve mutabakatlar
Reveal window alerts	Окно раскрытия	Alertas de revelación	揭示窗口提醒	공개 창 알림	Açıklama penceresi uyarıları
Self-Keeper & claims	Self-Keeper и клеймы	Self-Keeper y reclamos	自动守护与领取	셀프 키퍼 및 청구	Self-Keeper ve talepler
Session lifecycle	Жизненный цикл сессий	Ciclo de sesiones	会话周期	세션 상태	Oturum yaşam döngüsü
Oracle & volatility	Оракул и волатильность	Oráculo y volatilidad	预言机与波动率	오라클 및 변동성	Oracle ve oynaklık
Orders & fills	Ордера и исполнения	Órdenes y ejecuciones	订单与成交	주문 및 체결	Emirler ve gerçekleşmeler
Stops & targets	Стопы и тейки	Stops y objetivos	止损与目标	손절 및 목표가	Durdurmalar ve hedefler
Desk approvals	Согласования деска	Aprobaciones de mesa	交易台审批	데스크 승인	Masa onayları
Price & script alerts	Алерты цены и скриптов	Alertas de precio y script	价格与脚本提醒	가격 및 스크립트 알림	Fiyat ve betik uyarıları
Routine completions	Обычные завершения	Finalizaciones rutinarias	常规完成	일반 완료	Rutin tamamlanmalar
Task failures	Ошибки задач	Fallos de tareas	任务失败	작업 실패	Görev hataları
Action approvals	Подтверждения действий	Aprobaciones de acción	操作审批	작업 승인	İşlem onayları
Breaking headlines	Важные заголовки	Titulares urgentes	重要新闻头条	주요 헤드라인	Önemli başlıklar
Watchlist catalysts	Катализаторы вотчлиста	Catalizadores de seguimiento	自选催化事件	관심 종목 촉매	İzleme listesi katalizörleri
Prediction spreads	Спреды прогнозов	Spreads de predicción	预测市场价差	예측 시장 스프레드	Tahmin farkları
Completed runs	Завершённые запуски	Ejecuciones completadas	运行完成	실행 완료	Tamamlanan çalıştırmalar
Tool approvals	Подтверждения инструментов	Aprobaciones de herramientas	工具审批	도구 승인	Araç onayları
Provider & quota errors	Ошибки провайдера и квот	Errores de proveedor y cuota	提供商与配额错误	공급자 및 할당량 오류	Sağlayıcı ve kota hataları
Sends & receipts	Отправки и получения	Envíos y recibos	转账与收款	송금 및 수령	Gönderimler ve makbuzlar
Signer status	Статус подписанта	Estado del firmante	签名器状态	서명자 상태	İmzalayıcı durumu
Auto-spend limits	Лимиты авто-трат	Límites automáticos	自动支出上限	자동 지출 한도	Otomatik harcama limitleri
Solana RPC health	Состояние Solana RPC	Estado de Solana RPC	Solana RPC 状态	Solana RPC 상태	Solana RPC durumu
App updates	Обновления приложения	Actualizaciones de la app	应用更新	앱 업데이트	Uygulama güncellemeleri
Connection status	Статус соединения	Estado de conexión	连接状态	연결 상태	Bağlantı durumu
Instance health	Состояние узла	Salud de la instancia	实例健康	인스턴스 상태	Örnek sağlığı
Sound	Звук	Sonido	声音	사운드	Ses
Workspace layout	Макет пространства	Diseño del espacio	工作区布局	작업 공간 레이아웃	Çalışma alanı düzeni
View shortcuts	Показать клавиши	Ver atajos	查看快捷键	단축키 보기	Kısayolları görüntüle
Global	Глобальные	Global	全局	전역	Genel
Open shortcuts	Открыть клавиши	Abrir atajos	打开快捷键	단축키 열기	Kısayolları aç
Open Settings	Открыть настройки	Abrir configuración	打开设置	설정 열기	Ayarları aç
Toggle notifications	Переключить уведомления	Alternar notificaciones	切换通知	알림 전환	Bildirimleri aç/kapat
Go to Dashboard	Перейти на главную	Ir al panel	转到概览	대시보드로 이동	Panoya git
Go to Mine	Перейти в Mine	Ir a Mine	转到 Mine	Mine으로 이동	Mine bölümüne git
Go to Trade	Перейти в Trade	Ir a Trade	转到 Trade	Trade로 이동	Trade bölümüne git
Go to Tasks	Перейти в Tasks	Ir a Tasks	转到 Tasks	Tasks로 이동	Görevlere git
Go to News	Перейти в News	Ir a News	转到 News	News로 이동	Haberlere git
Go to Chat	Перейти в Chat	Ir a Chat	转到 Chat	Chat으로 이동	Sohbete git
Go to Wallets	Перейти в кошельки	Ir a carteras	转到钱包	지갑으로 이동	Cüzdanlara git
Close dialog or popover	Закрыть окно	Cerrar diálogo	关闭弹窗或菜单	창 또는 팝오버 닫기	Pencereyi kapat
Mine / Assets / Portfolio / Stake / Strategies	Mine / Активы / Портфель / Стейкинг / Стратегии	Mine / Activos / Portafolio / Stake / Estrategias	Mine / 资产 / 投资组合 / 质押 / 策略	Mine / 자산 / 포트폴리오 / 스테이킹 / 전략	Mine / Varlıklar / Portföy / Stake / Stratejiler
Switch curve preset (1–5)	Сменить пресет кривой (1–5)	Cambiar preajuste de curva (1–5)	切换曲线预设 (1–5)	커브 프리셋 전환 (1–5)	Eğri ön ayarını değiştir (1–5)
Focus Mine composer	Фокус на форму Mine	Enfocar compositor de Mine	聚焦 Mine 表单	Mine 입력창 포커스	Mine oluşturucuya odaklan
Submit Mine entry	Отправить заявку Mine	Enviar entrada de Mine	提交 Mine 订单	Mine 주문 제출	Mine girişi gönder
Load Smart Money skew	Загрузить Smart Money	Cargar sesgo Smart Money	加载聪明钱偏好	스마트 머니 편향 불러오기	Smart Money eğilimini yükle
Reveal / open Claims	Раскрыть / открыть выплаты	Revelar / abrir reclamos	揭示 / 打开领取	공개 / 청구 열기	Açıkla / talepleri aç
Open Claims	Открыть выплаты	Abrir reclamos	打开领取	청구 열기	Talepleri aç
Flip layout	Отразить макет	Invertir diseño	翻转布局	레이아웃 반전	Düzeni ters çevir
Focus search filter	Фокус на поиск	Enfocar filtro	聚焦搜索过滤	검색 필터 포커스	Arama filtresine odaklan
Focus market search	Фокус на поиск рынков	Enfocar búsqueda de mercados	聚焦市场搜索	마켓 검색 포커스	Pazar aramasına odaklan
Refresh market	Обновить рынок	Actualizar mercado	刷新市场	마켓 새로고침	Pazarı yenile
Focus news search	Фокус на поиск новостей	Enfocar búsqueda de noticias	聚焦新闻搜索	뉴스 검색 포커스	Haber aramasına odaklan
Refresh feed	Обновить ленту	Actualizar noticias	刷新资讯流	피드 새로고침	Akışı yenile
Focus filter	Фокус на фильтр	Enfocar filtro	聚焦筛选	필터 포커스	Filtreye odaklan
Refresh tasks	Обновить задачи	Actualizar tareas	刷新任务	작업 새로고침	Görevleri yenile
Focus composer	Фокус на ввод	Enfocar compositor	聚焦输入框	입력창 포커스	Oluşturucuya odaklan
EVM	EVM	EVM	EVM	EVM	EVM
EVM Wallets	EVM-кошельки	Billeteras EVM	EVM 钱包	EVM 지갑	EVM Cüzdanları
API Wallets	API-кошельки	Billeteras API	API 钱包	API 지갑	API Cüzdanları
Trade-only · No withdrawals	Только торговля · Без вывода	Solo trading · Sin retiros	仅交易 · 禁止提现	거래 전용 · 출금 불가	Yalnızca işlem · Çekim yok
Fund USDC	Пополнить USDC	Fondear USDC	充值 USDC	USDC 입금	USDC Yatır
Max daily volume (USD)	Макс. объём в день (USD)	Volumen diario máx. (USD)	每日最大交易量 (USD)	일일 최대 거래량 (USD)	Günlük maks. hacim (USD)
Connect API wallet	Подключить API-кошелёк	Conectar billetera API	连接 API 钱包	API 지갑 연결	API cüzdanı bağla
No Hyperliquid API wallets connected yet	API-кошельки Hyperliquid ещё не подключены	Aún no hay billeteras API de Hyperliquid conectadas	尚未连接 Hyperliquid API 钱包	연결된 Hyperliquid API 지갑이 아직 없습니다	Henüz bağlı Hyperliquid API cüzdanı yok
Default RPC	RPC по умолчанию	RPC predeterminado	默认 RPC	기본 RPC	Varsayılan RPC
Default EVM RPC	EVM RPC по умолчанию	RPC EVM predeterminado	默认 EVM RPC	기본 EVM RPC	Varsayılan EVM RPC
Default EVM RPC updated	EVM RPC по умолчанию обновлён	RPC EVM predeterminado actualizado	默认 EVM RPC 已更新	기본 EVM RPC 업데이트됨	Varsayılan EVM RPC güncellendi
Enter an RPC URL	Введите URL RPC	Ingresa una URL de RPC	请输入 RPC URL	RPC URL을 입력하세요	Bir RPC URL girin
HD Cluster	HD-кластер	Clúster HD	HD 集群	HD 클러스터	HD Kümesi
Create or import a linked HD wallet fleet derived from a single recovery seed.	Создайте или импортируйте связанную группу HD-кошельков из одной seed-фразы.	Crea o importa una flota de billeteras HD vinculadas desde una única semilla de recuperación.	创建或导入从单个恢复种子派生的关联 HD 钱包组。	단일 복구 시드에서 파생된 연결된 HD 지갑 그룹을 생성하거나 가져옵니다.	Tek bir kurtarma tohumundan türetilen bağlantılı HD cüzdan grubu oluşturun veya içe aktarın.
Evacuate	Эвакуировать	Evacuar	紧急撤离	긴급 회수	Boşalt
Freeze active non-vault wallets and sweep all available SOL & SPL balances into a designated Vault wallet.	Заморозить активные не-Vault кошельки и перевести все доступные балансы SOL и SPL в выбранный Vault.	Congela billeteras activas que no son Vault y transfiere todos los saldos de SOL y SPL a una bóveda designada.	冻结非金库钱包并将全部可用 SOL 与 SPL 余额归集到指定金库钱包。	활성 비-볼트 지갑을 동결하고 모든 SOL 및 SPL 잔액을 지정된 볼트 지갑으로 이동합니다.	Kasa dışı etkin cüzdanları dondurun ve tüm SOL ile SPL bakiyelerini belirlenen Kasaya aktarın.
Automatic (Policy-Capped)	Авто (по лимитам)	Automático (con límites)	自动（受策略限额）	자동 (정책 한도 내)	Otomatik (Limitli)
Auto-stake WENSAT	Авто-стейкинг WENSAT	Auto-staking WENSAT	自动质押 WENSAT	WENSAT 자동 스테이킹	WENSAT otomatik stake
Swaps & Limit Orders	Свопы и лимитные ордера	Swaps y órdenes límite	兑换与限价单	스왑 및 지정가 주문	Takaslar ve Limit Emirleri
DeFi & LP	DeFi и LP	DeFi y LP	DeFi 与流动性	DeFi 및 LP	DeFi ve LP
Transfers out	Исходящие переводы	Transferencias salientes	转出权限	외부 전송	Dış Transferler
Swap & rate guardrails	Ограничения свопов и частоты	Límites de swap y frecuencia	兑换与频率限制	스왑 및 빈도 제한	Takas ve sıklık sınırları
Daily spend cap (USD)	Дневной лимит трат (USD)	Tope de gasto diario (USD)	每日支出上限 (USD)	일일 지출 한도 (USD)	Günlük harcama sınırı (USD)
Paste @wallet:handle or Solana address	Вставьте @wallet:handle или адрес Solana	Pega @wallet:handle o dirección de Solana	粘贴 @wallet:handle 或 Solana 地址	@wallet:handle 또는 Solana 주소 붙여넣기	@wallet:handle veya Solana adresi yapıştırın
Check fills	Проверьте исполнения	Revisar ejecuciones	检查成交	체결 확인	Gerçekleşen işlemleri kontrol et
Paper history unavailable	История симуляции недоступна	Historial simulado no disponible	模拟交易历史不可用	모의 거래 내역을 불러올 수 없습니다	Sanal işlem geçmişi kullanılamıyor
All Paper fills since reset	Все исполнения в симуляции с момента сброса	Todas las ejecuciones simuladas desde el reinicio	重置后的所有模拟成交	초기화 이후 모든 모의 체결	Sıfırlamadan bu yana tüm sanal işlemler
Paper lots	Лоты симуляции	Lotes simulados	模拟交易批次	모의 거래 로트	Sanal işlem lotları
Export CSV	Экспорт CSV	Exportar CSV	导出 CSV	CSV 내보내기	CSV Dışa Aktar
Wallet sections	Разделы кошельков	Secciones de billeteras	钱包分区	지갑 섹션	Cüzdan bölümleri
RPC	RPC	RPC	RPC	RPC	RPC
RPC URL (optional)	URL RPC (необязательно)	URL de RPC (opcional)	RPC URL（可选）	RPC URL(선택 사항)	RPC URL (isteğe bağlı)
Custom RPC URL	Свой URL RPC	URL de RPC personalizada	自定义 RPC URL	사용자 지정 RPC URL	Özel RPC URL
Custom RPC URL (optional · inherits	Свой URL RPC (опц. · наследует	URL RPC personalizada (opc. · hereda	自定义 RPC URL（可选 · 继承	사용자 지정 RPC URL(선택 · 상속	Özel RPC URL (isteğe bağlı · devralır
Fallback RPC URL (optional)	Резервный URL RPC (опц.)	URL de RPC de respaldo (opcional)	备用 RPC URL（可选）	대체 RPC URL(선택 사항)	Yedek RPC URL (isteğe bağlı)
Use default RPC	RPC по умолчанию	Usar RPC predeterminado	使用默认 RPC	기본 RPC 사용	Varsayılan RPC kullan
Using default RPC	Используется RPC по умолчанию	Usando RPC predeterminado	正在使用默认 RPC	기본 RPC 사용 중	Varsayılan RPC kullanılıyor
RPC endpoint updated	Эндпоинт RPC обновлён	Punto final RPC actualizado	RPC 节点已更新	RPC 엔드포인트 업데이트됨	RPC uç noktası güncellendi
No EVM wallets yet	EVM-кошельков пока нет	Aún no hay billeteras EVM	暂无 EVM 钱包	아직 EVM 지갑이 없습니다	Henüz EVM cüzdanı yok
Create your first EVM wallet	Создайте первый EVM-кошелёк	Crea tu primera billetera EVM	创建首个 EVM 钱包	첫 번째 EVM 지갑 만들기	İlk EVM cüzdanınızı oluşturun
Create EVM Wallet	Создать EVM-кошелёк	Crear billetera EVM	创建 EVM 钱包	EVM 지갑 생성	EVM Cüzdanı Oluştur
Add EVM Wallet	Добавить EVM-кошелёк	Agregar billetera EVM	添加 EVM 钱包	EVM 지갑 추가	EVM Cüzdanı Ekle
EVM 0x address	EVM-адрес 0x	Dirección EVM 0x	EVM 0x 地址	EVM 0x 주소	EVM 0x adresi
Allow AI & Bots automation	Разрешить ИИ и ботов	Permitir automatización de IA y bots	允许 AI 与机器人自动化	AI 및 봇 자동화 허용	Yapay Zeka ve Bot otomasyonuna izin ver
AI & Bots	ИИ и боты	IA y Bots	AI 与机器人	AI 및 봇	YZ ve Botlar
ETH Balance	Баланс ETH	Saldo de ETH	ETH 余额	ETH 잔액	ETH Bakiyesi
Spent Today	Потрачено за день	Gastado hoy	今日已花费	오늘 지출	Bugün Harcanan
Limits & RPC	Лимиты и RPC	Límites y RPC	限额与 RPC	한도 및 RPC	Limitler ve RPC
ERC-20 Token Watchlist	Список токенов ERC-20	Lista de tokens ERC-20	ERC-20 代币监控	ERC-20 토큰 목록	ERC-20 Token İzleme Listesi
Paste ERC-20 0x contract address	Вставьте 0x адрес контракта ERC-20	Pega la dirección 0x del contrato ERC-20	粘贴 ERC-20 0x 合约地址	ERC-20 0x 컨트랙트 주소 붙여넣기	ERC-20 0x sözleşme adresini yapıştırın
Check token	Проверить токен	Verificar token	查询代币	토큰 확인	Token kontrol et
No EVM transactions recorded yet	EVM-транзакции ещё не записаны	Aún no hay transacciones EVM registradas	暂无 EVM 交易记录	기록된 EVM 거래가 아직 없습니다	Henüz kayıtlı EVM işlemi yok
Max per trade (ETH)	Макс. на сделку (ETH)	Máximo por operación (ETH)	单笔上限 (ETH)	건당 최대 (ETH)	İşlem başı maks. (ETH)
Daily limit (ETH)	Дневной лимит (ETH)	Límite diario (ETH)	每日限额 (ETH)	일일 한도 (ETH)	Günlük limit (ETH)
Min gas reserve (ETH)	Мин. резерв газа (ETH)	Reserva mínima de gas (ETH)	最低 Gas 保留 (ETH)	최소 가스 예비금 (ETH)	Min. gas rezervi (ETH)
Allowed recipients & Auto-Sweep	Получатели и авто-сбор	Destinatarios permitidos y barrido automático	白名单地址与自动归集	허용 수신자 및 자동 스윕	İzinli alıcılar ve Otomatik Süpürme
Paste @wallet:handle or 0x address	Вставьте @wallet:handle или адрес 0x	Pega @wallet:handle o dirección 0x	粘贴 @wallet:handle 或 0x 地址	@wallet:handle 또는 0x 주소 붙여넣기	@wallet:handle veya 0x adresi yapıştırın
Auto-sweep destination	Адрес для авто-сбора	Destino de barrido automático	自动归集目标	자동 스윕 대상	Otomatik süpürme hedefi
To (@wallet:handle or 0x address)	Кому (@wallet:handle или 0x)	Para (@wallet:handle o dirección 0x)	收款方（@wallet:handle 或 0x 地址）	받는 주소(@wallet:handle 또는 0x)	Alıcı (@wallet:handle veya 0x)
ERC-20 token (optional)	Токен ERC-20 (опц.)	Token ERC-20 (opcional)	ERC-20 代币（可选）	ERC-20 토큰(선택 사항)	ERC-20 token (isteğe bağlı)
Token contract (0x...)	Контракт токена (0x...)	Contrato del token (0x...)	代币合约 (0x...)	토큰 컨트랙트 (0x...)	Token sözleşmesi (0x...)
Transaction submitted	Транзакция отправлена	Transacción enviada	交易已提交	트랜잭션 제출됨	İşlem gönderildi
Transfer failed	Ошибка перевода	Error en la transferencia	转账失败	전송 실패	Transfer başarısız
Backup passphrase (min 12 chars)	Пароль резервной копии (от 12 симв.)	Frase de respaldo (mín. 12 caracteres)	备份密码（至少 12 位）	백업 암호(최소 12자)	Yedek parolası (en az 12 karakter)
Download Encrypted Backup	Скачать шифрованную копию	Descargar respaldo cifrado	下载加密备份	암호화 백업 다운로드	Şifreli Yedeği İndir
Could not create EVM wallet	Не удалось создать EVM-кошелёк	No se pudo crear la billetera EVM	无法创建 EVM 钱包	EVM 지갑을 생성하지 못했습니다	EVM cüzdanı oluşturulamadı
Could not update EVM policy	Не удалось обновить политику EVM	No se pudo actualizar la política EVM	无法更新 EVM 策略	EVM 정책을 업데이트하지 못했습니다	EVM politikası güncellenemedi
Could not update default RPC	Не удалось обновить RPC по умолчанию	No se pudo actualizar el RPC predeterminado	无法更新默认 RPC	기본 RPC를 업데이트하지 못했습니다	Varsayılan RPC güncellenemedi
Could not update RPC	Не удалось обновить RPC	No se pudo actualizar el RPC	无法更新 RPC	RPC를 업데이트하지 못했습니다	RPC güncellenemedi
Could not update state	Не удалось обновить состояние	No se pudo actualizar el estado	无法更新状态	상태를 업데이트하지 못했습니다	Durum güncellenemedi
Could not export key	Не удалось экспортировать ключ	No se pudo exportar la clave	无法导出私钥	키를 내보내지 못했습니다	Anahtar dışa aktarılamadı
Could not remove wallet	Не удалось удалить кошелёк	No se pudo eliminar la billetera	无法移除钱包	지갑을 제거하지 못했습니다	Cüzdan kaldırılamadı
Wallet removed	Кошелёк удалён	Billetera eliminada	钱包已移除	지갑 제거됨	Cüzdan kaldırıldı
Wallet frozen	Кошелёк заморожен	Billetera congelada	钱包已冻结	지갑 동결됨	Cüzdan donduruldu
Wallet unfrozen	Кошелёк разморожен	Billetera descongelada	钱包已解冻	지갑 동결 해제됨	Cüzdan çözülüp etkinleştirildi
Approve above ceiling	Одобрять выше лимита	Aprobar por encima del tope	超限审批	한도 초과 시 승인	Tavanın üzerinde onayla
Sim	Сим.	Sim.	模拟	모의	Simülasyon
Trade only	Только торговля	Solo trading	仅限交易	거래 전용	Yalnızca işlem
Max lev	Макс. плечо	Apal. máx.	最大杠杆	최대 레버리지	Maks. kaldıraç
Public RPC	Публичный RPC	RPC público	公共 RPC	퍼블릭 RPC	Herkese açık RPC
Public RPC active	Публичный RPC активен	RPC público activo	公共 RPC 已启用	퍼블릭 RPC 사용 중	Herkese açık RPC etkin
Use Public RPC	Использовать публичный RPC	Usar RPC público	使用公共 RPC	퍼블릭 RPC 사용	Herkese açık RPC kullan
Recommended: Helius	Рекомендуется: Helius	Recomendado: Helius	推荐：Helius	추천: Helius	Önerilen: Helius
Public RPC is rate-limited. Add a private RPC for reliable mining & swaps.	Публичный RPC ограничен по частоте запросов. Добавьте приватный RPC для стабильного майнинга и обменов.	El RPC público tiene límite de frecuencia. Añada un RPC privado para minería e intercambios estables.	公共 RPC 有速率限制，建议添加私有 RPC 以确保挖矿和兑换稳定。	퍼블릭 RPC는 속도 제한이 있습니다. 안정적인 마이닝 및 스왑을 위해 프라이빗 RPC를 추가하세요.	Herkese açık RPC hız sınırlıdır. Güvenilir madencilik ve takaslar için özel bir RPC ekleyin.
Unlimited	Без лимита	Sin límite	无限制	무제한	Sınırsız
24h credit usage	Расход кредитов за 24ч	Uso de créditos 24h	24 小时额度消耗	24시간 크레딧 사용량	24 saatlik kredi kullanımı
Helius Billing Sync	Синхронизация биллинга Helius	Sincronización Helius	Helius 账单同步	Helius 과금 동기화	Helius Fatura Eşitleme
Credits	Кредиты	Créditos	额度	크레딧	Krediler
Helius Project ID	ID проекта Helius	ID de proyecto Helius	Helius 项目 ID	Helius 프로젝트 ID	Helius Proje Kimliği
Connect Helius Billing	Подключить биллинг Helius	Conectar facturación Helius	连接 Helius 账单	Helius 과금 연결	Helius Faturasını Bağla
Routing & Execution APIs	API маршрутизации и исполнения	APIs de enrutamiento y ejecución	路由与执行 API	라우팅 및 실행 API	Yönlendirme ve Yürütme API'leri
0.20% Swap fee	Комиссия обмена 0,20%	Comisión de swap 0.20%	0.20% 兑换费	0.20% 스왑 수수료	%0,20 Takas ücreti
Fased Swap fee: 0.20% standard · 0.10% WENSAT staker · 0% FCODE Pro	Комиссия Fased Swap: 0,20% стандарт · 0,10% стейкеры WENSAT · 0% FCODE Pro	Comisión Fased Swap: 0.20% estándar · 0.10% staker WENSAT · 0% FCODE Pro	Fased 兑换费用：标准 0.20% · WENSAT 质押 0.10% · FCODE Pro 0%	Fased 스왑 수수료: 일반 0.20% · WENSAT 스테이커 0.10% · FCODE Pro 0%	Fased Takas ücreti: %0,20 standart · %0,10 WENSAT stake · %0 FCODE Pro
Public RPC (rate-limited)	Публичный RPC (с лимитом)	RPC público (con límite)	公共 RPC（限速）	퍼블릭 RPC (속도 제한)	Herkese açık RPC (hız sınırlı)
Mining Performance	Эффективность майнинга	Rendimiento de minería	挖矿表现	마이닝 성과	Madencilik Performansı
Vault Treasury	Казначейство сейфа	Tesorería de bóveda	金库资产	볼트 금고	Kasa Hazinesi
Trading Portfolio	Торговый портфель	Portafolio de trading	交易投资组合	트레이딩 포트폴리오	İşlem Portföyü
Net SOL flow	Чистый поток SOL	Flujo neto de SOL	SOL 净流量	순 SOL 흐름	Net SOL akışı
Claims / Rounds	Клеймы / Раунды	Reclamos / Rondas	领取 / 轮次	청구 / 라운드	Talepler / Turlar
Swaps / Fees	Обмены / Комиссии	Swaps / Comisiones	兑换 / 费用	스왑 / 수수료	Takaslar / Ücretler
Inflow	Приток	Entrada	流入	유입	Giriş
Outflow	Отток	Salida	流出	유출	Çıkış
Cumulative SOL flow	Кумулятивный поток SOL	Flujo acumulado de SOL	累计 SOL 流量	누적 SOL 흐름	Kümülatif SOL akışı
Activity summary	Сводка активности	Resumen de actividad	活动摘要	활동 요약	Etkinlik özeti
Swaps	Обмены	Swaps	兑换	스왑	Takaslar
Fees	Комиссии	Comisiones	手续费	수수료	Ücretler
Portfolio & Risk	Портфель и риски	Portafolio y riesgo	投资组合与风险	포트폴리오 및 리스크	Portföy ve Risk
Margin used	Исп. маржа	Margen usado	已用保证金	사용 증거금	Kullanılan teminat
Loading positions…	Загрузка позиций…	Cargando posiciones…	正在加载仓位…	포지션 불러오는 중…	Pozisyonlar yükleniyor…
uPnL	Нереализ. PnL	PnL no real.	未实现盈亏	미실현 손익	Gerçekleşmemiş K/Z
Unrealized PnL	Нереализованный PnL	PnL no realizado	未实现盈亏	미실현 손익	Gerçekleşmemiş Kâr/Zarar
On-Chain Watchlist	Ончейн-наблюдение	Lista de vigilancia on-chain	链上关注列表	온체인 워치리스트	Zincir Üstü İzleme Listesi
Chain filter	Фильтр сети	Filtro de red	链过滤	체인 필터	Ağ filtresi
Check Now	Проверить сейчас	Comprobar ahora	立即检查	지금 확인	Şimdi Kontrol Et
Checking...	Проверка...	Comprobando...	检查中...	확인 중...	Kontrol ediliyor...
Batch Import (.txt)	Импорт списком (.txt)	Importar lote (.txt)	批量导入 (.txt)	일괄 가져오기 (.txt)	Toplu İçe Aktar (.txt)
Add Address	Добавить адрес	Agregar dirección	添加地址	주소 추가	Adres Ekle
Solana or 0x EVM Address	Адрес Solana или 0x EVM	Dirección Solana o 0x EVM	Solana 或 0x EVM 地址	Solana 또는 0x EVM 주소	Solana veya 0x EVM Adresi
Min alert delta ($)	Мин. изменение ($)	Delta mínimo ($)	最小变动提醒 ($)	최소 알림 변동 ($)	Min uyarı farkı ($)
Add to Watchlist	Добавить в список	Agregar a vigilancia	添加到关注列表	워치리스트에 추가	İzleme Listesine Ekle
No watched addresses yet	Нет отслеживаемых адресов	Sin direcciones vigiladas aún	暂无关注地址	아직 등록된 주소가 없습니다	Henüz izlenen adres yok
Last Signal	Последний сигнал	Última señal	最新动态	최근 신호	Son Sinyal
Mute alerts	Отключить уведомления	Silenciar alertas	静音警报	알림 끄기	Uyarıları sessize al
Enable alerts	Включить уведомления	Activar alertas	开启警报	알림 켜기	Uyarıları aç
Alerts On	Уведомления вкл.	Alertas activas	警报开启	알림 켜짐	Uyarılar Açık
Alerts Muted	Уведомления откл.	Alertas silenciadas	警报静音	알림 꺼짐	Uyarılar Sessiz
Automate reaction in Tasks	Автоматизировать в Задачах	Automatizar reacción en Tareas	在任务中自动响应	작업에서 자동화	Görevlerde otomatikleştir
Automate	Автомат.	Automatizar	自动化	자동화	Otomatikleştir
Remove watched address	Удалить адрес	Eliminar dirección vigilada	移除关注地址	관심 주소 삭제	İzlenen adresi kaldır
Batch Import Watchlist (.txt)	Пакетный импорт (.txt)	Importar lista (.txt)	批量导入关注列表 (.txt)	워치리스트 일괄 가져오기 (.txt)	Toplu İzleme İçe Aktarma (.txt)
Upload .txt / .csv	Загрузить .txt / .csv	Subir .txt / .csv	上传 .txt / .csv	.txt / .csv 업로드	.txt / .csv yükle
Fallback chain (optional)	Сеть по умолчанию (необяз.)	Red de respaldo (opcional)	默认链（可选）	기본 체인 (선택)	Yedek ağ (isteğe bağlı)
Auto-detect (Solana / 0x EVM)	Автоопределение (Solana / 0x EVM)	Detección automática (Solana / 0x EVM)	自动识别 (Solana / 0x EVM)	자동 감지 (Solana / 0x EVM)	Otomatik algıla (Solana / 0x EVM)
Addresses (one per line)	Адреса (по одному в строке)	Direcciones (una por línea)	地址（每行一个）	주소 (한 줄에 하나씩)	Adresler (her satıra bir tane)
lines	строк	líneas	行	줄	satır
Import Addresses	Импортировать адреса	Importar direcciones	导入地址	주소 가져오기	Adresleri İçe Aktar
Importing...	Импорт...	Importando...	导入中...	가져오는 중...	İçe aktarılıyor...
Source Asset	Исходный актив	Activo origen	源资产	출발 자산	Kaynak Varlık
Destination Chain	Целевая сеть	Red destino	目标链	도착 체인	Hedef Ağ
Destination 0x Address	0x-адрес назначения	Dirección 0x destino	目标 0x 地址	도착 0x 주소	Hedef 0x Adresi
Bridge	Мост	Puente	跨链桥	브리지	Köprü
Wallet Cluster	Кластер кошельков	Clúster de wallets	钱包集群	지갑 클러스터	Cüzdan Kümesi
Backup HD	Бэкап HD	Respaldo HD	备份 HD	HD 백업	HD Yedekle
Batch Operations	Пакетные операции	Operaciones por lote	批量操作	일괄 작업	Toplu İşlemler
Distribute SOL	Распределить SOL	Distribuir SOL	分发 SOL	SOL 분배	SOL Dağıt
Consolidate to Vault	Собрать в хранилище	Consolidar en bóveda	归集到金库	금고로 통합	Kasada Topla
Reclaim Rent	Вернуть ренту	Reclamar renta	回收租金	임대료 회수	Kira İadesi Al
Cluster Allocation	Распределение кластера	Asignación del clúster	集群资产分布	클러스터 배분	Küme Dağılımı
Cluster Wallets	Кошельки кластера	Wallets del clúster	集群钱包	클러스터 지갑	Küme Cüzdanları
Automate in Tasks	Автоматизировать в Задачах	Automatizar en Tareas	在任务中自动化	작업에서 자동화	Görevlerde Otomatikleştir
Mining Trigger	Триггер майнинга	Disparador de minería	挖矿触发器	마이닝 트리거	Madencilik Tetikleyicisi
Every round	Каждый раунд	Cada ronda	每轮	매 라운드	Her tur
Round settled	Завершение раунда	Ronda liquidada	回合结算后	라운드 정산 시	Tur sonuçlandığında
Price move	Движение цены	Movimiento de precio	价格波动	가격 변동	Fiyat hareketi
Watched wallet	Отслеживаемый кошелёк	Wallet vigilada	关注钱包	관심 지갑	İzlenen cüzdan
Watched wallet activity	Активность отслеживаемого кошелька	Actividad de wallet vigilada	关注钱包动态	관심 지갑 활동	İzlenen cüzdan etkinliği
Solana Wallets	Кошельки Solana	Wallets Solana	Solana 钱包	Solana 지갑	Solana Cüzdanları
HD Clusters	HD-кластеры	Clústeres HD	HD 集群	HD 클러스터	HD Kümeler
Transfer mode	Режим перевода	Modo de transferencia	转账模式	전송 모드	Transfer modu
Provider + Network fee	Комиссия провайдера и сети	Tarifa proveedor + red	服务费 + 网络费	제공자 + 네트워크 수수료	Sağlayıcı + Ağ ücreti
Perps Task	Задача по фьючерсам	Tarea de perpetuos	永续合约任务	무기한 선물 작업	Vadeli Görevi
EVM Task	Задача EVM	Tarea EVM	EVM 任务	EVM 작업	EVM Görevi
Watch Alert	Оповещение наблюдения	Alerta de vigilancia	关注提醒	관심 지갑 알림	İzleme Uyarısı
Watchlist batch imported	Список наблюдения импортирован	Lista importada por lotes	关注列表批量导入成功	워치리스트 일괄 가져오기 완료	İzleme listesi toplu içe aktarıldı
Removed from Watchlist	Удалено из списка наблюдения	Eliminado de vigilancia	已从关注列表移除	워치리스트에서 제거됨	İzleme listesinden kaldırıldı
Added to Watchlist	Добавлено в список наблюдения	Agregado a vigilancia	已添加到关注列表	워치리스트에 추가됨	İzleme listesine eklendi
added	добавлено	agregados	已添加	추가됨	eklendi
skipped	пропущено	omitidos	已跳过	건너뜀	atlandı
invalid	неверно	inválidos	无效	유효하지 않음	geçersiz
wallets	кошельков	wallets	个钱包	지갑	cüzdan
API & Usage	API и лимиты	API y uso	API 与用量	API 및 사용량	API ve Kullanım
RPC & Routing Quotas	Квоты RPC и маршрутизации	Cuotas de RPC y rutas	RPC 与路由配额	RPC 및 라우팅 할당량	RPC ve Yönlendirme Kotaları
Get key	Получить ключ	Obtener clave	获取密钥	키 발급	Anahtar al
Receive Asset	Получаемый актив	Activo a recibir	接收资产	수신 자산	Alınacak Varlık
Settling	Расчёт…	Liquidando…	结算中…	정산 중…	Takas ediliyor
Refunded	Возвращено	Reembolsado	已退款	환불됨	İade edildi
Optional (defaults to this wallet)	Необязательно (по умолчанию этот кошелёк)	Opcional (por defecto esta cartera)	可选（默认为当前钱包）	선택 사항(기본값: 현재 지갑)	İsteğe bağlı (varsayılan bu cüzdan)
Target Network	Целевая сеть	Red de destino	目标网络	대상 네트워크	Hedef Ağ
Source Network	Исходная сеть	Red de origen	源网络	출발 네트워크	Kaynak Ağ
Enter a valid Solana address	Введите корректный адрес Solana	Introduce una dirección Solana válida	请输入有效的 Solana 地址	유효한 Solana 주소를 입력하세요	Geçerli bir Solana adresi girin
Sign & Bridge	Подписать и перевести	Firmar y puentear	签名并跨链	서명 및 브리지	İmzala ve Köprüle
Could not send bridge transfer	Не удалось отправить мост-перевод	No se pudo enviar la transferencia del puente	无法发送跨链转账	브리지 전송을 실행하지 못했습니다	Köprü transferi gönderilemedi
My Solana Wallets	Мои кошельки Solana	Mis carteras Solana	我的 Solana 钱包	내 Solana 지갑	Solana Cüzdanlarım
Rename wallet	Переименовать кошелёк	Renombrar cartera	重命名钱包	지갑 이름 변경	Cüzdanı yeniden adlandır
Save name	Сохранить имя	Guardar nombre	保存名称	이름 저장	Adı kaydet
Wallet renamed	Кошелёк переименован	Cartera renombrada	钱包已重命名	지갑 이름이 변경되었습니다	Cüzdan yeniden adlandırıldı
Failed to rename wallet	Не удалось переименовать кошелёк	No se pudo renombrar la cartera	重命名钱包失败	지갑 이름 변경 실패	Cüzdan yeniden adlandırılamadı
Swap fee	Комиссия обмена	Comisión de swap	兑换费用	스왑 수수료	Takas ücreti
Auto-stake mined rewards	Авто-стейк добытых наград	Auto-staking de recompensas minadas	自动质押挖矿奖励	채굴 보상 자동 스테이킹	Kazılan ödülleri otomatik stake et
Auto-sweep excess to Vault	Авто-перевод излишка в Сейф	Auto-barrido del excedente a Bóveda	自动将多余资产归集至金库	초과 자산 금고로 자동 스윕	Fazlayı Kasaya otomatik aktar
Cap reached	Лимит исчерпан	Límite alcanzado	已达上限	한도 도달	Limit doldu
Low reserve	Низкий резерв	Reserva baja	储备偏低	예비 잔액 부족	Düşük rezerv
RPC error	Ошибка RPC	Error de RPC	RPC 错误	RPC 오류	RPC hatası
Auto-check cadence	Интервал автопроверки	Intervalo de autocomprobación	自动检查周期	자동 확인 주기	Otomatik kontrol sıklığı
Auto: Off	Авто: Выкл	Auto: No	自动：关闭	자동: 끔	Oto: Kapalı
Auto: 1m	Авто: 1м	Auto: 1m	自动：1分钟	자동: 1분	Oto: 1dk
Auto: 5m	Авто: 5м	Auto: 5m	自动：5分钟	자동: 5분	Oto: 5dk
Hyperliquid (0x · Zero RPC)	Hyperliquid (0x · без RPC)	Hyperliquid (0x · sin RPC)	Hyperliquid（0x · 无需 RPC）	Hyperliquid (0x · RPC 불필요)	Hyperliquid (0x · RPC gerekmez)
Usage & APIs	Использование и API	Uso y APIs	用量与 API	사용량 및 API	Kullanım ve API'ler
Helius Billing & Credits Sync	Биллинг и кредиты Helius	Facturación y créditos Helius	Helius 账单与额度同步	Helius 청구 및 크레딧 동기화	Helius Faturalandırma ve Kredi Senkronizasyonu
Per-Engine Solana RPC Quotas	Квоты Solana RPC по движкам	Cuotas Solana RPC por motor	按引擎划分的 Solana RPC 配额	엔진별 Solana RPC 할당량	Motor Bazlı Solana RPC Kotaları
Save Engine Caps	Сохранить лимиты движков	Guardar límites de motor	保存引擎上限	엔진 한도 저장	Motor Limitlerini Kaydet
Engine RPC quota updated	Квота RPC движка обновлена	Cuota RPC del motor actualizada	引擎 RPC 配额已更新	엔진 RPC 할당량이 업데이트됨	Motor RPC kotası güncellendi
Routing API Keys	Ключи API маршрутизации	Claves API de enrutamiento	路由 API 密钥	라우팅 API 키	Yönlendirme API Anahtarları
Jupiter Swap API	Jupiter Swap API	Jupiter Swap API	Jupiter Swap API	Jupiter Swap API	Jupiter Swap API
Jupiter API key	API-ключ Jupiter	Clave API de Jupiter	Jupiter API 密钥	Jupiter API 키	Jupiter API anahtarı
Jupiter API key saved	API-ключ Jupiter сохранён	Clave API de Jupiter guardada	Jupiter API 密钥已保存	Jupiter API 키가 저장됨	Jupiter API anahtarı kaydedildi
Jupiter API key cleared	API-ключ Jupiter очищен	Clave API de Jupiter eliminada	Jupiter API 密钥已清除	Jupiter API 키가 삭제됨	Jupiter API anahtarı temizlendi
Helius billing sync saved	Синхронизация Helius сохранена	Sincronización de Helius guardada	Helius 账单同步已保存	Helius 청구 동기화가 저장됨	Helius faturalandırma senkronizasyonu kaydedildi
Pause engine	Приостановить движок	Pausar motor	暂停引擎	엔진 일시중지	Motoru duraklat
Resume engine	Возобновить движок	Reanudar motor	恢复引擎	엔진 재개	Motoru sürdür
Choose wallet or contact…	Выберите кошелёк или контакт…	Elige cartera o contacto…	选择钱包或联系人…	지갑 또는 연락처 선택…	Cüzdan veya kişi seçin…
API wallet setup guide	Справка по настройке API-кошельков	Guía de configuración de API Wallets	API 钱包设置指南	API 지갑 설정 안내	API cüzdanı kurulum rehberi
Trade-only Exchange API Keys	Торговые API-ключи бирж	Claves API solo para operar	仅交易型交易所 API 密钥	거래 전용 거래소 API 키	Yalnızca İşlem Borsa API Anahtarları
Open API Wallet Docs	Открыть документацию API Wallets	Abrir docs de API Wallets	打开 API 钱包文档	API 지갑 문서 열기	API Cüzdanı Dokümanlarını Aç
Rename cluster	Переименовать кластер	Renombrar clúster	重命名集群	클러스터 이름 변경	Kümeyi yeniden adlandır
Cluster renamed	Кластер переименован	Clúster renombrado	集群已重命名	클러스터 이름이 변경됨	Küme yeniden adlandırıldı
Audit	Аудит	Auditoría	审计	감사	Denetim
Workflow Steps	Этапы сценария	Pasos del flujo	工作流步骤	워크플로 단계	İş akışı adımları
Trading Cluster	Группа торговых кошельков	Grupo de trading	交易钱包组	거래 지갑 그룹	İşlem kümesi
Cluster	Кластер	Clúster	集群	클러스터	Küme
Cluster Recovery Backup	Резервная копия кластера	Copia de seguridad del clúster	集群恢复备份	클러스터 복구 백업	Küme Kurtarma Yedeği
Import Cluster	Импорт кластера	Importar clúster	导入集群	클러스터 가져오기	Kümeyi İçe Aktar
Restore Cluster	Восстановить кластер	Restaurar clúster	恢复集群	클러스터 복원	Kümeyi Geri Yükle
Review wallet addresses	Проверить адреса кошельков	Revisar direcciones de billeteras	核对钱包地址	지갑 주소 검토	Cüzdan adreslerini incele
Check each address before restoring. All wallets start frozen.	Перед восстановлением проверьте каждый адрес. Все кошельки будут заморожены.	Comprueba cada dirección antes de restaurar. Todas las billeteras se restauran congeladas.	恢复前请核对每个地址。恢复后所有钱包均处于冻结状态。	복원하기 전에 각 주소를 확인하세요. 복원된 모든 지갑은 동결 상태입니다.	Geri yüklemeden önce her adresi kontrol edin. Tüm cüzdanlar dondurulmuş olarak geri yüklenir.
Restore unverified	Восстановление не проверено	Restauración sin verificar	恢复尚未验证	복원 확인 안 됨	Geri yükleme doğrulanmadı
Cluster name	Название кластера	Nombre del clúster	集群名称	클러스터 이름	Küme adı
Wallets (1-25)	Кошельки (1–25)	Carteras (1–25)	钱包数量（1–25）	지갑 수(1~25)	Cüzdan sayısı (1–25)
Cluster size must be between 1 and 25 wallets	В кластере должно быть от 1 до 25 кошельков	El clúster debe tener entre 1 y 25 carteras	集群必须包含 1 到 25 个钱包	클러스터에는 지갑이 1~25개 있어야 합니다	Kümede 1 ile 25 arasında cüzdan bulunmalıdır
Copy recovery JSON	Скопировать JSON для восстановления	Copiar JSON de recuperación	复制恢复 JSON	복구 JSON 복사	Kurtarma JSON’unu kopyala
Encrypted cluster recovery archive	Зашифрованный архив для восстановления кластера	Archivo cifrado de recuperación del clúster	加密的集群恢复存档	암호화된 클러스터 복구 파일	Şifreli küme kurtarma arşivi
Export encrypted HD backup	Экспортировать зашифрованную резервную копию HD	Exportar copia de seguridad HD cifrada	导出加密的 HD 备份	암호화된 HD 백업 내보내기	Şifreli HD yedeğini dışa aktar
HD recovery JSON	JSON для восстановления HD-кошелька	JSON de recuperación HD	HD 恢复 JSON	HD 복구 JSON	HD kurtarma JSON’u
Invalid recovery JSON archive	Неверный JSON-архив восстановления	Archivo JSON de recuperación no válido	恢复 JSON 存档无效	복구 JSON 파일이 올바르지 않습니다	Geçersiz kurtarma JSON arşivi
Passphrase must be at least 12 characters	Парольная фраза должна содержать не менее 12 символов	La frase de contraseña debe tener al menos 12 caracteres	密码短语至少需要 12 个字符	암호 문구는 12자 이상이어야 합니다	Parola en az 12 karakter olmalıdır
Recovery JSON file or paste	Выберите файл JSON для восстановления или вставьте его содержимое	Selecciona el archivo JSON de recuperación o pega su contenido	选择恢复 JSON 文件或粘贴内容	복구 JSON 파일 선택 또는 내용 붙여넣기	Kurtarma JSON dosyasını seçin veya içeriğini yapıştırın
Recovery passphrase	Парольная фраза для восстановления	Frase de contraseña de recuperación	恢复密码短语	복구 암호 문구	Kurtarma parolası
Cluster recovery backup downloaded	Резервная копия кластера скачана	Copia de seguridad del clúster descargada	集群恢复备份已下载	클러스터 복구 백업이 다운로드됨	Küme kurtarma yedeği indirildi
Wallets & Stats	Кошельки и статистика	Carteras y estadísticas	钱包与统计	지갑 및 통계	Cüzdanlar ve İstatistikler
Credits used	Использовано кредитов	Créditos usados	已用额度	사용된 크레딧	Kullanılan krediler
Cycle ends	Окончание цикла	Fin del ciclo	周期结束	주기 종료	Döngü sonu
Lite / Unkeyed	Lite / без ключа	Lite / sin clave	轻量 / 无密钥	라이트 / 키 없음	Lite / Anahtarsız
Investigate	Расследование	Investigar	链上侦查	온체인 추적	İncele
Inspect holders	Анализ держателей	Inspeccionar titulares	分析持币分布	보유자 분석	Sahipleri incele
Wallet Flow	Потоки кошелька	Flujo de cartera	钱包资金流	지갑 자금 흐름	Cüzdan Akışı
Token Bubble Map	Пузырьковая карта токена	Mapa de burbujas del token	代币气泡关联图	토큰 버블 맵	Token Baloncuk Haritası
Connected Clusters	Связанные кластеры	Clústeres conectados	关联钱包集群	연결된 클러스터	Bağlı Kümeler
Top 10 Held	Топ-10 держит	Top 10 posee	前10持仓占比	상위 10 보유 비중	İlk 10 Payı
Largest Cluster	Крупнейший кластер	Mayor clúster	最大集群占比	최대 클러스터	En Büyük Küme
LP / Burn	LP / Сжигание	LP / Quema	LP / 销毁	LP / 소각	LP / Yakım
Origin Funder	Источник фондирования	Financiador original	初始资金来源	최초 자금 출처	İlk Fonlayan
Pivot 1-Hop	Перейти на 1 шаг	Explorar 1 salto	追踪下一跳	1단계 추적	1 Adım İlerle
Watch cluster	Отслеживать кластер	Vigilar clúster	追踪该集群	클러스터 감시	Kümeyi izle
Mint Renounced	Минт отозван	Mint renunciado	铸币权已放弃	민트 권한 포기됨	Basım İptal Edildi
Mint Auth Active	Минт активен	Mint activo	铸币权未放弃	민트 권한 활성	Basım Yetkisi Aktif
Freeze Renounced	Заморозка отозвана	Congelación renunciada	冻结权已放弃	동결 권한 포기됨	Dondurma İptal Edildi
Freeze Auth Active	Заморозка активна	Congelación activa	冻结权未放弃	동결 권한 활성	Dondurma Yetkisi Aktif
Top Holders	Крупнейшие держатели	Principales titulares	前排持币大户	상위 보유자	En Büyük Sahipler
RPC Quotas	Квоты RPC	Cuotas RPC	RPC 配额	RPC 한도	RPC Kotaları
Deep multi-hop cluster scan	Глубокий многошаговый скан кластеров	Escaneo profundo multicapa de clústeres	深度多跳关联簇扫描	심층 다중 홉 클러스터 스캔	Derin çok adımlı küme taraması
Hide dust (< 0.05 SOL)	Скрыть пыль (< 0.05 SOL)	Ocultar polvo (< 0.05 SOL)	隐藏粉尘 (< 0.05 SOL)	소액 스팸 숨기기 (< 0.05 SOL)	Toz işlemleri gizle (< 0.05 SOL)
Watching	В списке	Observando	已关注	감시 중	İzleniyor
Watch Token	Отслеживать токен	Seguir token	关注代币	토큰 감시	Tokenı İzle
Entities	Узлы	Entidades	实体	엔티티	Varlıklar
Interactions	Взаимодействия	Interacciones	交互次数	상호작용	Etkileşimler
Tracked	Отслеживается	Rastreados	已追踪	추적 중	Takip Edilen
Watched	Наблюдение	Seguimiento	监控中	감시 목록	İzlenen
All tags	Все теги	Todas las etiquetas	全部标签	전체 태그	Tüm etiketler
Token Mint	Адрес токена	Mint del token	代币 Mint	토큰 민트	Token Mint
Tags	Теги	Etiquetas	标签	태그	Etiketler
Add tag	Добавить тег	Añadir etiqueta	添加标签	태그 추가	Etiket ekle
Remove tag	Удалить тег	Quitar etiqueta	移除标签	태그 제거	Etiketi kaldır
Whale Alert	Сигнал кита	Alerta de ballena	巨鲸警报	고래 알림	Balina Uyarısı
Token Alert	Сигнал токена	Alerta de token	代币警报	토큰 알림	Token Uyarısı
24h Change	Изм. за 24ч	Cambio 24h	24小时涨跌	24시간 변동	24s Değişim
Holdings	Активы	Tenencias	持仓数	보유 자산	Varlık Sayısı
No empty token accounts to reclaim	Нет пустых токен-аккаунтов для возврата аренды	No hay cuentas de tokens vacías para reclamar	没有可回收租金的空代币账户	임대료를 회수할 빈 토큰 계정이 없습니다	Kira iadesi alınacak boş token hesabı yok
Reclaimed	Возвращено	Reclamado	已回收	회수 완료	İade Edildi
Spot	Спот	Spot	现货	현물	Spot
Perps	Бессрочные	Perpetuos	永续合约	무기한 선물	Vadeli
Market type	Тип рынка	Tipo de mercado	市场类型	시장 유형	Piyasa türü
Search Hyperliquid markets	Поиск рынков Hyperliquid	Buscar mercados Hyperliquid	搜索 Hyperliquid 市场	Hyperliquid 시장 검색	Hyperliquid piyasalarında ara
Press Open to chart custom ticker	Нажмите Открыть для своего тикера	Pulsa Abrir para ver el ticker personalizado	点击打开查看自定义代码图表	사용자 지정 티커 차트를 열려면 열기를 누르세요	Özel sembol için Aç'a basın
Loading markets...	Загрузка рынков...	Cargando mercados...	正在加载市场...	시장 불러오는 중...	Piyasalar yükleniyor...
Searching Solana tokens...	Поиск токенов Solana...	Buscando tokens de Solana...	正在搜索 Solana 代币...	Solana 토큰 검색 중...	Solana tokenları aranıyor...
Open mint	Открыть mint	Abrir mint	打开 Mint	민트 열기	Mint aç
Reverse	Перевернуть	Invertir	反手	반전	Ters Çevir
Reversed	Перевернуто	Invertido	已反手	반전 완료	Ters Çevrildi
Reverse position failed	Не удалось перевернуть позицию	Error al invertir posición	反手平开失败	포지션 반전 실패	Pozisyon ters çevirme başarısız
Order plan not found	План ордера не найден	Plan de orden no encontrado	未找到订单计划	주문 계획을 찾을 수 없습니다	Emir planı bulunamadı
replacement failed	ошибка замены	error al reemplazar	替换失败	교체 실패	değiştirme başarısız
Modify failed	Ошибка изменения	Error al modificar	修改失败	수정 실패	Değişiklik başarısız
More intervals	Больше интервалов	Más intervalos	更多时间周期	더 많은 시간 간격	Daha fazla aralık
Chart price scale	Шкала цены графика	Escala de precio del gráfico	图表价格刻度	차트 가격 척도	Grafik fiyat ölçeği
MCap	Капит.	Cap.	市值	시가총액	Piyasa Değeri
Swap markers	Маркеры свопов	Marcadores de swap	兑换标记	스왑 마커	Takas işaretçileri
Chart provider	Провайдер графика	Proveedor de gráfico	图表数据源	차트 제공자	Grafik sağlayıcısı
Rate limited	Лимит запросов	Límite de tasa	请求受限	요청 제한됨	Hız sınırı
Liq	Ликв.	Liq.	强平	청산	Lik.
iso	изо	ais	逐仓	격리	izole
cross	кросс	cruz	全仓	교차	çapraz
Spot signing coming next; use Paper mode	Спот-подпись скоро; используйте демо	Firma spot próximamente; usa modo Papel	现货签名即将上线；请先使用模拟模式	현물 서명 곧 지원 예정; 모의 모드 사용	Spot imzalama yakında; Deneme modunu kullanın
Select Buy side	Выбрать сторону покупки	Seleccionar lado compra	选择买入方向	매수 방향 선택	Alım yönü seç
Select Sell side	Выбрать сторону продажи	Seleccionar lado venta	选择卖出方向	매도 방향 선택	Satım yönü seç
Toggle Price / MCap (Solana)	Переключить Цена / Капит. (Solana)	Alternar Precio / Cap. (Solana)	切换价格/市值 (Solana)	가격 / 시가총액 전환 (Solana)	Fiyat / Piyasa Değeri değiştir (Solana)
Switch chart interval	Сменить интервал графика	Cambiar intervalo del gráfico	切换图表周期	차트 시간 간격 전환	Grafik aralığını değiştir
Chart Data Providers	Провайдеры графиков	Proveedores de gráficos	图表数据提供商	차트 데이터 제공자	Grafik Veri Sağlayıcıları
Chart & Market API Quotas	Квоты API графиков и рынка	Cuotas de API de gráficos y mercado	图表与行情 API 配额	차트 및 마켓 API 할당량	Grafik ve Piyasa API Kotaları
Default · Free	По умолчанию · Бесплатно	Predeterminado · Gratis	默认 · 免费	기본값 · 무료	Varsayılan · Ücretsiz
API key saved	API-ключ сохранён	Clave API guardada	API 密钥已保存	API 키가 저장되었습니다	API anahtarı kaydedildi
API key cleared	API-ключ удалён	Clave API eliminada	API 密钥已清除	API 키가 삭제되었습니다	API anahtarı temizlendi
Could not save provider key	Не удалось сохранить ключ провайдера	No se pudo guardar la clave	无法保存提供商密钥	제공자 키를 저장할 수 없습니다	Sağlayıcı anahtarı kaydedilemedi
Could not clear provider key	Не удалось удалить ключ провайдера	No se pudo eliminar la clave	无法清除提供商密钥	제공자 키를 삭제할 수 없습니다	Sağlayıcı anahtarı temizlenemedi
Could not update provider	Не удалось обновить провайдера	No se pudo actualizar el proveedor	无法更新提供商	제공자를 업데이트할 수 없습니다	Sağlayıcı güncellenemedi
Enter API key	Введите API-ключ	Introduce clave API	输入 API 密钥	API 키 입력	API anahtarı girin
Clear Key	Очистить ключ	Borrar clave	清除密钥	키 지우기	Anahtarı Temizle
Leverage updated	Плечо обновлено	Apalancamiento actualizado	杠杆已更新	레버리지가 업데이트됨	Kaldıraç güncellendi
Leverage update failed	Не удалось обновить плечо	Error al actualizar apalancamiento	杠杆更新失败	레버리지 업데이트 실패	Kaldıraç güncellenemedi
Order modified	Ордер изменён	Orden modificada	订单已修改	주문이 수정됨	Emir değiştirildi
Confirm opposite leg	Подтвердить обратную позицию	Confirmar posición opuesta	确认反向开仓	반대 포지션 확인	Karşı yönü onayla
Start Feeds	Запустить фиды	Iniciar feeds	启动数据源	피드 시작	Akışları Başlat
Stop Feeds	Остановить фиды	Detener feeds	停止数据源	피드 중지	Akışları Durdur
Feeds started	Фиды запущены	Feeds iniciados	数据源已启动	피드가 시작됨	Akışlar başlatıldı
Feeds stopped	Фиды остановлены	Feeds detenidos	数据源已停止	피드가 중지됨	Akışlar durduruldu
Failed to update feeds	Не удалось обновить фиды	Error al actualizar feeds	更新数据源失败	피드 업데이트 실패	Akışlar güncellenemedi
Orderflow & Watchlist	Поток ордеров и список	Flujo de órdenes y lista	订单流与自选列表	오더플로우 및 관심 목록	Emir Akışı ve İzleme Listesi
Book & Tape	Стакан и лента	Libro y cinta	盘口与逐笔成交	호가창 및 체결 내역	Defter ve İşlem Akışı
Workspaces	Рабочие области	Espacios de trabajo	工作区	작업 공간	Çalışma Alanları
Open in new tab	Открыть в новой вкладке	Abrir en nueva pestaña	在新标签页中打开	새 탭에서 열기	Yeni sekmede aç
Delete workspace	Удалить область	Eliminar espacio	删除工作区	작업 공간 삭제	Çalışma alanını sil
New workspace	Новая область	Nuevo espacio	新建工作区	새 작업 공간	Yeni çalışma alanı
Duplicate current workspace	Дублировать текущую область	Duplicar espacio actual	复制当前工作区	현재 작업 공간 복제	Mevcut çalışma alanını çoğalt
Rename current workspace	Переименовать область	Renombrar espacio actual	重命名当前工作区	현재 작업 공간 이름 변경	Mevcut çalışma alanını yeniden adlandır
Save as template...	Сохранить как шаблон...	Guardar como plantilla...	另存为模板...	템플릿으로 저장...	Şablon olarak kaydet...
Manage templates...	Управление шаблонами...	Gestionar plantillas...	管理模板...	템플릿 관리...	Şablonları yönet...
No saved templates	Нет сохранённых шаблонов	Sin plantillas guardadas	暂无已保存模板	저장된 템플릿 없음	Kayıtlı şablon yok
Compact tabs	Компактные вкладки	Pestañas compactas	紧凑标签栏	컴팩트 탭	Kompakt sekmeler
Export backup	Экспорт резервной копии	Exportar copia de seguridad	导出备份	백업 내보내기	Yedeği dışa aktar
Import backup	Импорт резервной копии	Importar copia de seguridad	导入备份	백업 가져오기	Yedeği içe aktar
Tick aggregation	Агрегация тиков	Agregación de ticks	最小变动聚合	틱 집계	Tick birleştirme
Recording 24/7	Запись 24/7	Grabando 24/7	24/7 录制中	24/7 기록 중	7/24 Kayıt
Rec 24/7	Запись 24/7	Grabar 24/7	24/7 录制	24/7 기록	7/24 Kaydet
Unfinished Auction	Незавершённый аукцион	Subasta inconclusa	未完成拍卖	미완료 옥션	Tamamlanmamış Müzayede
Stacked	Стек	Apilado	堆叠失衡	스택 불균형	Yığılmış
Max Δ	Макс Δ	Δ Máx	最大净量	최대 델타	Maks Δ
Min Δ	Мин Δ	Δ Mín	最小净量	최소 델타	Min Δ
Record Footprint 24/7	Запись футпринта 24/7	Grabar footprint 24/7	24/7 录制足迹图	24/7 풋프린트 기록	Footprint'i 7/24 Kaydet
Recording	Запись	Grabando	录制中	기록 중	Kaydediliyor
Visible Volume Profile	Видимый профиль объёма	Perfil de volumen visible	可见成交量分布	가시 범위 매물대	Görünür Hacim Profili
Session Volume Profile	Сессионный профиль объёма	Perfil de volumen de sesión	时段成交量分布	세션 매물대	Seans Hacim Profili
OI & Funding	ОИ и фандинг	OI y financiación	持仓量与资金费率	미결제약정 및 펀딩비	Açık Pozisyon ve Fonlama
Footprint mode	Режим футпринта	Modo footprint	足迹图模式	풋프린트 모드	Footprint modu
Bid×Ask	Bid×Ask	Bid×Ask	买×卖	매수×매도	Alış×Satış
Imb	Дисб.	Desb.	失衡	불균형	Dengesizlik
Session VP	Сесс. VP	VP Sesión	时段 VP	세션 VP	Seans HP
VP	VP	VP	成交量分布	매물대	HP
Spot CVD	Спот CVD	CVD Spot	现货 CVD	현물 CVD	Spot CVD
Perp CVD	Перп CVD	CVD Perp	永续 CVD	무기한 CVD	Vadeli CVD
Perp	Перп	Perp	永续	무기한	Vadeli
Failed to load indicators	Не удалось загрузить индикаторы	Error al cargar indicadores	加载指标失败	지표를 불러오지 못했습니다	Göstergeler yüklenemedi
Failed to evaluate indicator	Не удалось рассчитать индикатор	Error al evaluar el indicador	计算指标失败	지표 계산에 실패했습니다	Gösterge değerlendirilemedi
Sync Hub	Синхронизировать Hub	Sincronizar Hub	同步 Hub	Hub 동기화	Hub'ı Eşitle
Hub sync failed	Ошибка синхронизации Hub	Error al sincronizar Hub	Hub 同步失败	Hub 동기화 실패	Hub eşitlemesi başarısız oldu
Failed to install package	Не удалось установить пакет	Error al instalar el paquete	安装包失败	패키지 설치에 실패했습니다	Paket yüklenemedi
Imported	Импортировано	Importado	已导入	가져옴	İçe aktarıldı
Invalid JSON bundle	Некорректный JSON-пакет	Paquete JSON no válido	无效的 JSON 包	유효하지 않은 JSON 번들	Geçersiz JSON paketi
Import JSON	Импорт JSON	Importar JSON	导入 JSON	JSON 가져오기	JSON İçe Aktar
New indicator	Новый индикатор	Nuevo indicador	新建指标	새 지표	Yeni gösterge
Library	Библиотека	Biblioteca	库	라이브러리	Kütüphane
Hub	Hub	Hub	中心	허브	Hub
Search indicators	Поиск индикаторов	Buscar indicadores	搜索指标	지표 검색	Gösterge ara
No matching items	Нет подходящих элементов	No hay elementos coincidentes	没有匹配项	일치하는 항목 없음	Eşleşen öğe yok
FasedScript AST	AST FasedScript	AST de FasedScript	FasedScript AST	FasedScript AST	FasedScript AST
Save indicator	Сохранить индикатор	Guardar indicador	保存指标	지표 저장	Göstergeyi kaydet
Description	Описание	Descripción	描述	설명	Açıklama
Functions	Функции	Funciones	函数	함수	Fonksiyonlar
Live Preview	Предпросмотр	Vista previa en vivo	实时预览	실시간 미리보기	Canlı Önizleme
Evaluate	Рассчитать	Evaluar	评估	계산	Değerlendir
Parameters	Параметры	Parámetros	参数	매개변수	Parametreler
Plot series	Серии графиков	Series trazadas	绘图序列	플롯 시리즈	Çizim serileri
Bars	Бары	Velas	K线	봉	Mumlar
Run Evaluate to preview AST series output	Нажмите «Рассчитать» для предпросмотра AST-серий	Ejecuta Evaluar para previsualizar la salida AST	运行评估以预览 AST 序列输出	평가를 실행하여 AST 시리즈 출력을 미리 보세요	AST seri çıktısını önizlemek için Değerlendir'i çalıştırın
JSON file	Файл JSON	Archivo JSON	JSON 文件	JSON 파일	JSON dosyası
Bundle JSON	JSON-пакет	JSON del paquete	包 JSON	번들 JSON	Paket JSON
Search strategies	Поиск стратегий	Buscar estrategias	搜索策略	전략 검색	Strateji ara
Open in Tasks	Открыть в Задачах	Abrir en Tareas	在任务中打开	작업에서 열기	Görevlerde Aç
Automated tasks	Автоматические задачи	Tareas automatizadas	自动化任务	자동화 작업	Otomatik görevler
Trading paused	Торговля приостановлена	Trading pausado	交易已暂停	거래가 일시 중지되었습니다	İşlem duraklatıldı
Trading resumed	Торговля возобновлена	Trading reanudado	交易已恢复	거래가 재개되었습니다	İşlem yeniden başlatıldı
Risk %	Риск %	Riesgo %	风险 %	리스크 %	Risk %
Size to ticket	В ордер	Aplicar al ticket	填入下单面板	주문에 적용	Emre uygula
Alert armed	Алерт активирован	Alerta activada	警报已设置	알림이 설정되었습니다	Alarm kuruldu
Sync symbol	Синхр. символ	Sincronizar símbolo	同步交易对	심볼 동기화	Sembolü eşitle
Sym	Сим	Sím	币种	심볼	Sem
Sync interval	Синхр. таймфрейм	Sincronizar intervalo	同步周期	시간대 동기화	Zaman dilimini eşitle
TF	ТФ	TF	周期	TF	ZD
Anchored VWAP	Якорный VWAP	VWAP anclado	锚定 VWAP	고정 VWAP	Çapalı VWAP
Long R:R	Лонг R:R	R:R Largo	做多盈亏比	롱 R:R	Long R:R
Short R:R	Шорт R:R	R:R Corto	做空盈亏比	숏 R:R	Short R:R
Price Alert	Ценовой алерт	Alerta de precio	价格警报	가격 알림	Fiyat Alarmı
AI Copilot	ИИ-копилот	Copiloto IA	AI 副驾	AI 코파일럿	AI Yardımcı
AI Copilot unavailable	ИИ-копилот недоступен	Copiloto IA no disponible	AI 副驾不可用	AI 코파일럿을 사용할 수 없습니다	AI Yardımcı kullanılamıyor
Connect AI provider in Settings	Подключите ИИ-провайдера в Настройках	Conecta un proveedor de IA en Ajustes	请在设置中连接 AI 提供商	설정에서 AI 제공업체를 연결하세요	Ayarlar'da bir AI sağlayıcısı bağlayın
Structure	Структура	Estructura	结构	구조	Yapı
Key levels	Ключевые уровни	Niveles clave	关键价位	주요 가격대	Önemli seviyeler
Risk plan	План риска	Plan de riesgo	风控计划	리스크 계획	Risk planı
Open in Chat	Открыть в чате	Abrir en chat	在对话中打开	채팅에서 열기	Sohbette Aç
Ask copilot	Спросить копилота	Preguntar al copiloto	向副驾提问	코파일럿에게 질문	Yardımcıya sor
Bar Replay	Повтор баров	Repetición de velas	K 线回放	봉 리플레이	Mum Tekrarı
Replay bar	Бар повтора	Barra de repetición	回放 K 线	리플레이 봉	Tekrar mumu
Play	Старт	Reproducir	播放	재생	Oynat
Reset	Сбросить	Restablecer	重置	초기화	Sıfırla
Speed	Скорость	Velocidad	倍速	배속	Hız
Flat	Закрыть	Cerrar pos.	平仓	청산	Kapat
Read-only reference feed	Справочный фид только для чтения	Fuente de referencia de solo lectura	只读参考行情源	읽기 전용 참조 피드	Salt okunur referans akışı
Read-only · Paper	Чтение · Симуляция	Solo lectura · Paper	只读 · 模拟盘	읽기 전용 · 모의투자	Salt okunur · Sanal
Reference overlay	Справочное наложение	Superposición de referencia	参考叠加	참조 오버레이	Referans katmanı
Reference	Справка	Referencia	参考	참조	Referans
Pools	Пулы	Pools	资金池	유동성 풀	Havuzlar
Terminal	Терминал	Terminal	交易终端	터미널	Terminal
Cross-venue HL orders	Кросс-биржевые ордера HL	Órdenes HL entre mercados	跨平台 HL 订单	교차 거래소 HL 주문	Çapraz platform HL emirleri
Restore chart	Свернуть график	Restaurar gráfico	还原图表	차트 복원	Grafiği küçült
Expand chart	Развернуть график	Expandir gráfico	展开图表	차트 확대	Grafiği genişlet
Delete drawing	Удалить рисунок	Eliminar dibujo	删除绘图	드로잉 삭제	Çizimi sil
Drawings	Рисунки	Dibujos	绘图	드로잉	Çizimler
Exec via HL	Исполнить в HL	Ejec. vía HL	通过 HL 执行	HL 통해 실행	HL ile uygula
Resize chart	Изменить высоту графика	Redimensionar gráfico	调整图表大小	차트 크기 조정	Grafik boyutunu ayarla
Link group	Группа связи	Grupo de enlace	联动组	연동 그룹	Bağlantı grubu
Text	Текст	Texto	文本	텍스트	Metin
Measure	Линейка	Medir	测距	측정	Ölçüm
Magnet	Магнит	Imán	磁铁吸附	자석 스냅	Mıknatıs
Red	Красный	Rojo	红	빨강	Kırmızı
Blue	Синий	Azul	蓝	파랑	Mavi
Green	Зелёный	Verde	绿	초록	Yeşil
Economic calendar	Экономический календарь	Calendario económico	财经日历	경제 캘린더	Ekonomik takvim
Est. Liq Map	Карта ликвидаций (оц.)	Mapa de liq. est.	预估清算分布	예상 청산 맵	Tahmini Tasfiye Haritası
Macro blackout (min)	Блэкаут макро (мин)	Bloqueo macro (min)	宏观黑窗期(分钟)	거시 지표 차단(분)	Makro kesinti (dk)
Market Intel	Рыночный интел	Inteligencia de mercado	市场情报	시장 인텔	Piyasa İstihbaratı
HL	HL	HL	HL	HL	HL
DeFi	DeFi	DeFi	DeFi	DeFi	DeFi
Calendar	Календарь	Calendario	日历	캘린더	Takvim
Screener	Скринер	Screener	筛选器	스크리너	Tarayıcı
Liq Map	Карта ликв.	Mapa liq.	清算地图	청산 맵	Tasfiye Haritası
Seasonality	Сезонность	Estacionalidad	季节性	계절성	Mevsimsellik
OI	OI	OI	持仓量	미결제약정	Açık Pozisyon
Fund	Фандинг	Financ.	资金费率	펀딩비	Fonlama
Vault TVL	TVL хранилищ	TVL bóvedas	金库 TVL	볼트 TVL	Kasa TVL
Stables	Стейблы	Estables	稳定币	스테이블	Stabil Koinler
Chains	Сети	Cadenas	公链	체인	Ağlar
Protocols	Протоколы	Protocolos	协议	프로토콜	Protokoller
Stablecoins	Стейблкоины	Stablecoins	稳定币	스테이블코인	Stabil Koinler
Gate	Защита	Filtro	风控门	게이트	Kapı
UTC Session Heatmap	Тепловая карта сессий UTC	Mapa de sesiones UTC	UTC 时段热力图	UTC 세션 히트맵	UTC Seans Isı Haritası
71 tools	71 инстр.	71 herram.	71 工具	71 도구	71 araç
Amount USD	Сумма USD	Monto USD	金额 USD	금액 USD	Tutar USD
Auto	Авто	Auto	自动	자동	Oto
Automate task	Автоматизировать	Automatizar tarea	自动化任务	작업 자동화	Görev otomatikleştir
Bias	Уклон	Sesgo	偏向	편향	Eğilim
Deploy	Запустить	Desplegar	部署	배포	Dağıt
Deploy a workflow template to start building.	Выберите шаблон процесса для запуска.	Despliegue una plantilla de flujo para comenzar.	部署工作流模板以开始构建。	워크플로 템플릿을 배포하여 시작하세요.	Başlamak için bir iş akışı şablonu dağıtın.
Dip %	Просадка %	Caída %	回撤 %	하락 %	Düşüş %
Grid Range Market-Maker	Сеточный маркет-мейкер	Market-maker en rejilla	网格区间做市	그리드 마켓메이커	Izgara Aralığı Piyasa Yapıcı
Smart DCA Accumulator	Умный DCA-накопитель	Acumulador DCA inteligente	智能 DCA 定投	스마트 DCA 매수	Akıllı DCA Biriktirici
TWAP + Macro Guard	TWAP + Макро-фильтр	TWAP + Filtro macro	TWAP + 宏观风控	TWAP + 거시 필터	TWAP + Makro Koruma
Grok / LLM Sentiment Breakout	Пробой по сентименту Grok / LLM	Ruptura por sentimiento Grok / LLM	Grok / LLM 情绪突破	Grok / LLM 심리 돌파	Grok / LLM Duyarlılık Kırılımı
Grid workflow	Сеточный процесс	Flujo de rejilla	网格工作流	그리드 워크플로	Izgara iş akışı
Levels	Уровни	Niveles	网格层数	레벨	Seviyeler
Lower price	Нижняя цена	Precio inferior	下限价格	하한가	Alt fiyat
Run completed	Запуск завершён	Ejecución completada	运行完成	실행 완료	Çalıştırma tamamlandı
Script	Скрипт	Script	脚本	스크립트	Betik
Task pins & grids	Задачи и сетки на графике	Pines de tareas y rejillas	任务标记与网格	작업 핀 및 그리드	Görev pinleri ve ızgaralar
Total USD	Всего USD	Total USD	总额 USD	총 USD	Toplam USD
Upper price	Верхняя цена	Precio superior	上限价格	상한가	Üst fiyat
Chart	График	Gráfico	图表	차트	Grafik
Freeform	Свободная	Libre	自由布局	자유 배치	Serbest
Freeform panes	Панели свободной сетки	Paneles libres	自由布局面板	자유 배치 패널	Serbest paneller
Order Ticket	Заявка	Orden	下单面板	주문 티켓	Emir Bileti
8h Funding	Ставка 8ч	Financ. 8h	8小时资金费	8시간 펀딩	8s Fonlama
Testnet faucet (claim free USDC)	Кран Testnet (получить USDC)	Faucet Testnet (obtener USDC)	测试网水龙头（领取免费 USDC）	테스트넷 수도꼭지 (무료 USDC)	Testnet musluğu (ücretsiz USDC al)
Reference Feeds	Справочные фиды	Feeds de referencia	参考行情	참조 피드	Referans Akışları
Reference Chart	Справочный график	Gráfico de referencia	参考图表	참조 차트	Referans Grafik
Strict	Строгий	Estricto	严格	엄격	Katı
Strict market filter	Строгий фильтр рынков	Filtro estricto de mercados	严格市场筛选	엄격 시장 필터	Katı piyasa filtresi
HIP-3	HIP-3	HIP-3	HIP-3	HIP-3	HIP-3
Tradfi	ТрадФи	TradFi	传统金融	전통금융	TradFi
Trending	В тренде	Tendencias	热门	인기	Popüler
Last Price	Последняя цена	Último precio	最新价	최근 가격	Son Fiyat
Open Interest	Открытый интерес	Interés abierto	未平仓量	미결제약정	Açık Faiz
Est. Margin	Оцен. маржа	Margen est.	预估保证金	예상 증거금	Tah. Teminat
Est. Liq Price	Оцен. цена ликв.	Precio liq. est.	预估强平价	예상 청산가	Tah. Lik. Fiyatı
Order Value	Стоимость ордера	Valor de orden	订单价值	주문 가치	Emir Değeri
Next Funding	След. фандинг	Próx. financ.	下次资金费	다음 펀딩	Sonraki Fonlama
Toggle size unit	Переключить единицу объёма	Cambiar unidad de tamaño	切换数量单位	수량 단위 전환	Miktar birimini değiştir
Leverage slider	Ползунок плеча	Control de apalancamiento	杠杆滑块	레버리지 슬라이더	Kaldıraç kaydırıcısı
TP (USDC)	TP (USDC)	TP (USDC)	止盈 (USDC)	익절 (USDC)	KA (USDC)
SL (USDC)	SL (USDC)	SL (USDC)	止损 (USDC)	손절 (USDC)	ZD (USDC)
Take profit	Тейк-профит	Take profit	止盈	익절	Kâr al
Stop loss	Стоп-лосс	Stop loss	止损	손절	Zarar durdur
Copy mint address	Копировать mint-адрес	Copiar dirección mint	复制 Mint 地址	민트 주소 복사	Mint adresini kopyala
Freezable	Замораживаемый	Congelable	可冻结	동결 가능	Dondurulabilir
Collapse	Свернуть	Contraer	收起	접기	Daralt
Ref	Справ.	Ref.	参考	참조	Ref
This feed is chart-only and read-only. You can simulate trades in Paper mode.	Этот фид только для графика и чтения. Сделки можно симулировать в демо-режиме.	Este feed es solo para gráfico y lectura. Puedes simular operaciones en modo Paper.	该数据源仅用于图表查看。可在模拟模式下测试交易。	이 피드는 차트 전용 읽기 모드입니다. 모의 모드에서 거래를 시뮬레이션할 수 있습니다.	Bu akış yalnızca grafik ve salt okunurdur. Deneme modunda işlem simüle edebilirsiniz.
This feed is chart-only. Route execution via Hyperliquid or test in Paper mode.	Этот фид только для графика. Исполняйте через Hyperliquid или тестируйте в демо-режиме.	Este feed es solo para gráfico. Ejecuta vía Hyperliquid o prueba en modo Paper.	该数据源仅用于图表展示。请通过 Hyperliquid 执行或在模拟模式下测试。	이 피드는 차트 전용입니다. Hyperliquid로 실행하거나 모의 모드에서 테스트하세요.	Bu akış yalnızca grafik içindir. Hyperliquid üzerinden yürütün veya Deneme modunda test edin.
Upload historical data	Загрузить историю	Subir datos históricos	上传历史数据	과거 데이터 업로드	Geçmiş veri yükle
Upload historical data…	Загрузить историю…	Subir datos históricos…	上传历史数据…	과거 데이터 업로드…	Geçmiş veri yükle…
Hide indicator	Скрыть индикатор	Ocultar indicador	隐藏指标	지표 숨기기	Göstergeyi gizle
Show indicator	Показать индикатор	Mostrar indicador	显示指标	지표 표시	Göstergeyi göster
Edit indicator	Настроить индикатор	Editar indicador	编辑指标	지표 편집	Göstergeyi düzenle
Remove indicator	Удалить индикатор	Quitar indicador	移除指标	지표 제거	Göstergeyi kaldır
Chart actions	Действия графика	Acciones del gráfico	图表操作	차트 작업	Grafik işlemleri
Copy price	Копировать цену	Copiar precio	复制价格	가격 복사	Fiyatı kopyala
Limit Buy	Лимитная покупка	Compra límite	限价买入	지정가 매수	Limit Alış
Limit Sell	Лимитная продажа	Venta límite	限价卖出	지정가 매도	Limit Satış
Add price alert	Добавить ценовой алерт	Añadir alerta de precio	添加价格提醒	가격 알림 추가	Fiyat alarmı ekle
Add horizontal line	Добавить горизонталь	Añadir línea horizontal	添加水平线	수평선 추가	Yatay çizgi ekle
Remove all drawings	Удалить всю разметку	Eliminar todos los dibujos	移除全部绘图	모든 드로잉 삭제	Tüm çizimleri kaldır
Paste or drop OHLCV CSV, JSON, or NDJSON data	Вставьте или перетащите OHLCV CSV, JSON или NDJSON	Pega o suelta datos OHLCV CSV, JSON o NDJSON	粘贴或拖入 OHLCV CSV、JSON 或 NDJSON 数据	OHLCV CSV, JSON 또는 NDJSON 데이터를 붙여넣거나 놓으세요	OHLCV CSV, JSON veya NDJSON verisi yapıştırın veya bırakın
Upload failed	Ошибка загрузки	Error al subir	上传失败	업로드 실패	Yükleme başarısız
Formats: CSV (TradingView / Binance / Yahoo), JSON, or NDJSON	Форматы: CSV (TradingView / Binance / Yahoo), JSON или NDJSON	Formatos: CSV (TradingView / Binance / Yahoo), JSON o NDJSON	支持格式：CSV (TradingView / Binance / Yahoo)、JSON 或 NDJSON	형식: CSV (TradingView / Binance / Yahoo), JSON 또는 NDJSON	Biçimler: CSV (TradingView / Binance / Yahoo), JSON veya NDJSON
Download CSV template	Скачать шаблон CSV	Descargar plantilla CSV	下载 CSV 模板	CSV 템플릿 다운로드	CSV şablonunu indir
Choose OHLCV file	Выбрать файл OHLCV	Elegir archivo OHLCV	选择 OHLCV 文件	OHLCV 파일 선택	OHLCV dosyası seç
Historical OHLCV payload	Данные OHLCV	Contenido histórico OHLCV	历史 OHLCV 数据内容	과거 OHLCV 데이터	Geçmiş OHLCV verisi
bars	баров	velas	根K线	봉	mum
Last	Послед.	Último	最新	최근	Son
Uploading...	Загрузка...	Subiendo...	上传中...	업로드 중...	Yükleniyor...
Upload to SQLite	Сохранить в SQLite	Guardar en SQLite	保存到 SQLite	SQLite에 저장	SQLite veritabanına yükle
Install CLI	Установить CLI	Instalar CLI	安装 CLI	CLI 설치	CLI yükle
Installing...	Установка...	Instalando...	正在安装...	설치 중...	Yükleniyor...
MCP Tools	Инструменты MCP	Herramientas MCP	MCP 工具	MCP 도구	MCP Araçları
Local data & Tasks	Локальные данные и задачи	Datos locales y tareas	本地数据与任务	로컬 데이터 및 작업	Yerel veriler ve Görevler
Deploy as Task	Запустить как задачу	Implementar como tarea	部署为任务	작업으로 배포	Görev olarak dağıt
GitHub registries	Репозитории GitHub	Registros de GitHub	GitHub 仓库源	GitHub 레지스트리	GitHub kayıtları
GitHub repo or index URL	GitHub репо или URL индекса	Repo de GitHub o URL índice	GitHub 仓库或索引 URL	GitHub 저장소 또는 인덱스 URL	GitHub deposu veya dizin URL'si
Hub cached	Кэш Hub	Caché de Hub	Hub 已缓存	Hub 캐시됨	Hub önbelleğe alındı
Signed JSON ready	Подписанный JSON готов	JSON firmado listo	签名 JSON 已就绪	서명된 JSON 준비됨	İmzalı JSON hazır
Copy signed JSON	Копировать JSON	Copiar JSON firmado	复制签名 JSON	서명 JSON 복사	İmzalı JSON kopyala
GitHub PR	PR GitHub	PR en GitHub	GitHub PR	GitHub PR	GitHub PR
FasedScript Signal	Сигнал FasedScript	Señal FasedScript	FasedScript 信号	FasedScript 시그널	FasedScript Sinyali
FasedScript Signal Bot	Бот FasedScript	Bot FasedScript	FasedScript 信号机器人	FasedScript 시그널 봇	FasedScript Sinyal Botu
Dip Filter	Фильтр просадки	Filtro de caída	逢低买入过滤	저점 매수 필터	Düşüş Filtresi
Notional USD	Сумма USD	Nocional USD	名义金额 USD	명목 금액 USD	İtibari Değer USD
Synced fills	Синхронизированные сделки	Ejecuciones sincronizadas	已同步成交	동기화된 체결	Senkronize edilen işlemler
Imported trades	Импортировано сделок	Operaciones importadas	已导入交易	가져온 거래	İçe aktarılan işlemler
Skipped	Пропущено	Omitidas	已跳过	건너뜀	Atlanan
All outcomes	Все исходы	Todos los resultados	全部结果	모든 결과	Tüm sonuçlar
Closed win	Закрыт в плюс	Cierre ganador	盈利平仓	수익 청산	Kazançlı kapanış
Closed loss	Закрыт в минус	Cierre perdedor	亏损平仓	손실 청산	Zararlı kapanış
Closed flat	Закрыт в ноль	Cierre plano	平价平仓	본절 청산	Başabaş kapanış
All sources	Все источники	Todas las fuentes	全部来源	모든 출처	Tüm kaynaklar
Filter tag	Фильтр по тегу	Filtrar etiqueta	按标签筛选	태그 필터	Etiket filtrele
Sync fills	Синхронизировать сделки	Sincronizar ejecuciones	同步成交	체결 동기화	İşlemleri senkronize et
Template	Шаблон	Plantilla	模板	템플릿	Şablon
Expectancy	Матожидание	Esperanza	期望收益	기댓값	Beklenen değer
Max drawdown	Макс. просадка	Drawdown máx.	最大回撤	최대 낙폭	Maks. düşüş
Equity & drawdown	Кривая капитала и просадка	Equidad y drawdown	净值与回撤	자산 곡선 및 낙폭	Bakiye ve düşüş
closed	закрыто	cerradas	已平仓	청산됨	kapandı
No closed trades in filter yet.	По текущему фильтру пока нет закрытых сделок.	Aún no hay operaciones cerradas con este filtro.	当前筛选下暂无已平仓交易。	현재 필터에 청산된 거래가 아직 없습니다.	Bu filtrede henüz kapalı işlem yok.
Best	Лучшая	Mejor	最佳	최고	En iyi
Worst	Худшая	Peor	最差	최저	En kötü
Drawdown	Просадка	Drawdown	回撤	낙폭	Düşüş
Calendar heatmap	Календарная карта	Mapa de calendario	日历热力图	캘린더 히트맵	Takvim ısı haritası
Attribution	Атрибуция	Atribución	归因分析	성과 귀인	Atıf analizi
Setups	Сетапы	Setups	交易形态	셋업	Kurulumlar
Symbols	Символы	Símbolos	标的	심볼	Semboller
No attribution buckets yet.	Пока нет данных для атрибуции.	Aún no hay segmentos de atribución.	暂无归因分组数据。	아직 귀인 분석 데이터가 없습니다.	Henüz atıf verisi yok.
Bucket	Группа	Segmento	分组	항목	Grup
Avg R	Ср. R	R prom.	平均 R	평균 R	Ort. R
Trade Journal	Торговый журнал	Diario de trading	交易日志	트레이딩 일지	İşlem Günlüğü
No journal entries yet.	Записей в журнале пока нет.	Aún no hay entradas en el diario.	暂无日志记录。	아직 일지 기록이 없습니다.	Henüz günlük kaydı yok.
Setup tag	Тег сетапа	Etiqueta de setup	形态标签	셋업 태그	Kurulum etiketi
Notes	Заметки	Notas	备注	메모	Notlar
Execution review note	Заметка по исполнению	Nota de revisión	执行复盘笔记	체결 복기 메모	İşlem inceleme notu
Lessons & Rules	Уроки и правила	Lecciones y reglas	教训与规则	교훈 및 규칙	Dersler ve Kurallar
Do not chase extended breakouts	Не догоняйте растянутые пробои	No persigas rupturas extendidas	不要追逐过度延伸的突破	과열된 돌파를 추격하지 마세요	Aşırı uzamış kırılımları kovalama
Default venue	Площадка по умолчанию	Mercado predeterminado	默认交易场所	기본 거래소	Varsayılan borsa
Default setup	Сетап по умолчанию	Setup predeterminado	默认形态	기본 셋업	Varsayılan kurulum
Choose CSV file	Выберите CSV-файл	Elegir archivo CSV	选择 CSV 文件	CSV 파일 선택	CSV dosyası seç
CSV payload	Данные CSV	Contenido CSV	CSV 内容	CSV 데이터	CSV içeriği
Supports Hyperliquid Fills CSV and broker trade exports	Поддерживаются CSV-выгрузки Hyperliquid Fills и экспорт брокеров	Compatible con CSV de Hyperliquid Fills y exportaciones de bróker	支持 Hyperliquid 成交 CSV 以及券商交易导出	Hyperliquid 체결 CSV 및 브로커 거래 내보내기를 지원합니다	Hyperliquid Fills CSV ve aracı kurum dışa aktarımlarını destekler
No SL	Без SL	Sin SL	无止损	SL 없음	SL yok
Only image files can be attached	Можно прикреплять только изображения	Solo se pueden adjuntar archivos de imagen	仅支持附加图片文件	이미지 파일만 첨부할 수 있습니다	Yalnızca görsel dosyaları eklenebilir
Image exceeds 256 KB or 800 KB total screenshot budget	Изображение превышает лимит 256 КБ или общий бюджет 800 КБ	La imagen supera los 256 KB o el límite total de 800 KB	图片超过 256 KB 或 800 KB 总截图配额	이미지가 256KB 또는 총 800KB 스크린샷 한도를 초과합니다	Görsel 256 KB veya toplam 800 KB ekran görüntüsü sınırını aşıyor
Import trades	Импортировать сделки	Importar operaciones	导入交易	거래 가져오기	İşlemleri içe aktar
Paper settings saved	Настройки Paper сохранены	Configuración Paper guardada	模拟账户设置已保存	모의 계좌 설정 저장됨	Deneme ayarları kaydedildi
Paper account reset	Счёт Paper сброшен	Cuenta Paper reiniciada	模拟账户已重置	모의 계좌 초기화됨	Deneme hesabı sıfırlandı
Paper settings	Настройки Paper	Configuración Paper	模拟账户设置	모의 계좌 설정	Deneme ayarları
Free margin	Свободная маржа	Margen libre	可用保证金	가용 증거금	Serbest teminat
Starting capital	Стартовый капитал	Capital inicial	初始资金	초기 자본	Başlangıç sermayesi
Slippage (bps)	Проскальз. (б.п.)	Deslizamiento (bps)	滑点 (bps)	슬리피지 (bps)	Kayma (bps)
Maker (bps)	Мейкер (б.п.)	Maker (bps)	挂单费率 (bps)	메이커 (bps)	Yapıcı (bps)
Taker (bps)	Тейкер (б.п.)	Taker (bps)	吃单费率 (bps)	테이커 (bps)	Alıcı (bps)
Trigger price	Триггер-цена	Precio de activación	触发价格	트리거 가격	Tetikleme fiyatı
Trail %	Трейл %	Trailing %	追踪 %	추적 %	Takip %
Subaccount	Субаккаунт	Subcuenta	子账户	서브계좌	Alt hesap
Master account	Основной счёт	Cuenta principal	主账户	마스터 계좌	Ana hesap
Duration (min)	Длительность (мин)	Duración (min)	时长 (分钟)	기간 (분)	Süre (dk)
Randomize slices	Случайные интервалы	Aleatorizar tramos	随机分片	랜덤 분할	Dilimleri rastgeleleştir
Auto-synced	Автосинхр.	Sincr. automática	自动同步	자동 동기화	Oto-senkronize
Clear DMS	Сброс DMS	Quitar DMS	清除开关	DMS 해제	DMS temizle
DMS 5m	DMS 5м	DMS 5m	5分钟开关	DMS 5분	DMS 5dk
Cancel All	Отменить все	Cancelar todo	全部撤单	전체 취소	Tümünü İptal Et
Margin delta USD	Дельта маржи USD	Delta de margen USD	保证金变动 USD	증거금 변경 USD	Marjin farkı USD
Hold	Блок.	Retenido	冻结	보류	Bloke
RO	RO	RO	只减仓	감축전용	RO
Perp ↔ Spot	Perp ↔ Spot	Perp ↔ Spot	永续 ↔ 现货	무기한 ↔ 현물	Perp ↔ Spot
To Perp (Spot → Perp)	На Perp (Спот → Perp)	A Perp (Spot → Perp)	转至永续 (现货 → 永续)	Perp로 전송 (현물 → Perp)	Perp'e (Spot → Perp)
To Spot (Perp → Spot)	На Spot (Perp → Спот)	A Spot (Perp → Spot)	转至现货 (永续 → 现货)	Spot으로 전송 (Perp → 현물)	Spot'a (Perp → Spot)
Amount (USDC)	Сумма (USDC)	Monto (USDC)	数量 (USDC)	수량 (USDC)	Miktar (USDC)
Sign with Custody EVM wallet	Подписать кошельком Custody EVM	Firmar con billetera EVM de Custody	使用托管 EVM 钱包签名	Custody EVM 지갑으로 서명	Custody EVM cüzdanı ile imzala
Transfer USDC	Перевести USDC	Transferir USDC	划转 USDC	USDC 전송	USDC Transfer Et
USDC transfer submitted	Перевод USDC отправлен	Transferencia USDC enviada	USDC 划转已提交	USDC 전송 제출됨	USDC transferi gönderildi
Approve Agent	Одобрить агента	Aprobar agente	授权代理	에이전트 승인	Ajanı Onayla
Agent approved on Hyperliquid	Агент одобрен в Hyperliquid	Agente aprobado en Hyperliquid	Hyperliquid 代理已授权	Hyperliquid 에이전트 승인됨	Ajan Hyperliquid'de onaylandı
Subaccounts	Субаккаунты	Subcuentas	子账户	서브계좌	Alt hesaplar
TWAP order submitted	TWAP-ордер отправлен	Orden TWAP enviada	TWAP 订单已提交	TWAP 주문 제출됨	TWAP emri gönderildi
Batch order submitted	Пакетный ордер отправлен	Orden por lotes enviada	批量订单已提交	일괄 주문 제출됨	Toplu emir gönderildi
Isolated margin updated	Изолированная маржа обновлена	Margen aislado actualizado	逐仓保证金已更新	격리 증거금 업데이트됨	İzole marjin güncellendi
Dead-man's switch updated	Таймер автоотмены обновлён	Interruptor de hombre muerto actualizado	自动撤单开关已更新	데드맨 스위치 업데이트됨	Otomatik iptal anahtarı güncellendi
Dead-man's switch cleared	Таймер автоотмены сброшен	Interruptor de hombre muerto desactivado	自动撤单开关已清除	데드맨 스위치 해제됨	Otomatik iptal anahtarı temizlendi
Orders cancelled	Ордера отменены	Órdenes canceladas	订单已取消	주문 취소됨	Emirler iptal edildi
Isolated margin update failed	Ошибка обновления маржи	Error al actualizar margen aislado	逐仓保证金更新失败	격리 증거금 업데이트 실패	İzole marjin güncellenemedi
Approve Agent failed	Ошибка одобрения агента	Error al aprobar agente	授权代理失败	에이전트 승인 실패	Ajan onayı başarısız
Enable Custody EVM signer or connect a browser wallet	Включите EVM-кошелёк Custody или подключите браузерный кошелёк	Habilita el firmante EVM de Custody o conecta una billetera del navegador	请启用托管 EVM 签名器或连接浏览器钱包	Custody EVM 서명자를 활성화하거나 브라우저 지갑을 연결하세요	Custody EVM imzalayıcısını etkinleştirin veya tarayıcı cüzdanı bağlayın
Action failed	Ошибка действия	Error de acción	操作失败	작업 실패	İşlem başarısız
Exchanges & Feeds	Биржи и потоки	Exchanges y feeds	交易所与数据源	거래소 및 피드	Borsalar ve Akışlar
Macro & News	Макро и новости	Macro y noticias	宏观与新闻	거시경제 및 뉴스	Makro ve Haberler
Solana & On-Chain	Solana и ончейн	Solana y on-chain	Solana 与链上数据	Solana 및 온체인	Solana ve Zincir Üstü
Custom CSV	Свой CSV	CSV personalizado	自定义 CSV	사용자 지정 CSV	Özel CSV
Quotas	Квоты	Cuotas	配额	할당량	Kotalar
Upload CSV / JSON	Загрузить CSV / JSON	Subir CSV / JSON	上传 CSV / JSON	CSV / JSON 업로드	CSV / JSON Yükle
Wallet RPCs & Quotas	RPC и квоты кошельков	RPCs y cuotas de cartera	钱包 RPC 与配额	지갑 RPC 및 할당량	Cüzdan RPC ve Kotaları
Live + Paper	Лайв + Демо	Real + Paper	实盘 + 模拟	실거래 + 모의	Canlı + Sanal
Feed + Paper	Поток + Демо	Datos + Paper	行情 + 模拟	피드 + 모의	Veri + Sanal
Custom slippage	Своё проскальзывание	Deslizamiento personalizado	自定义滑点	사용자 지정 슬리피지	Özel kayma
Security Audit	Аудит безопасности	Auditoría de seguridad	安全审计	보안 감사	Güvenlik Denetimi
Multi-Wallet	Мульти-кошелёк	Multi-cartera	多钱包协同	멀티 월렛	Çoklu Cüzdan
On-Chain Jupiter DCA	Ончейн Jupiter DCA	Jupiter DCA on-chain	链上 Jupiter 定投	온체인 Jupiter DCA	Zincir Üstü Jupiter DCA
Batch swap	Пакетный своп	Swap por lotes	批量兑换	일괄 스왑	Toplu takas
Batch quote	Пакетная котировка	Cotización por lotes	批量报价	일괄 견적	Toplu teklif
Batch swap submitted	Пакетный своп отправлен	Swap por lotes enviado	批量兑换已提交	일괄 스왑 전송됨	Toplu takas gönderildi
Batch swap failed	Ошибка пакетного свопа	Error en swap por lotes	批量兑换失败	일괄 스왑 실패	Toplu takas başarısız
Average entry	Средняя цена входа	Entrada promedio	平均入场价	평균 진입가	Ortalama giriş
Cost basis	Базовая стоимость	Base de costo	持仓成本	매입 원가	Maliyet temeli
Sell 25%	Продать 25%	Vender 25%	卖出 25%	25% 매도	%25 Sat
Sell 50%	Продать 50%	Vender 50%	卖出 50%	50% 매도	%50 Sat
Sell 100%	Продать 100%	Vender 100%	卖出 100%	100% 매도	%100 Sat
quoted	котировано	cotizado	已报价	견적 완료	tekliflendi
executed	исполнено	ejecutado	已执行	체결 완료	gerçekleşti
Modify	Изменить	Modificar	修改	수정	Düzenle
Modified	Изменено	Modificado	已修改	수정됨	Düzenlendi
TP/SL updated	TP/SL обновлён	TP/SL actualizado	止盈/止损已更新	TP/SL 업데이트됨	TP/SL güncellendi
Failed to set TP/SL	Не удалось задать TP/SL	No se pudo configurar TP/SL	设置止盈/止损失败	TP/SL 설정 실패	TP/SL ayarlanamadı
Cancelled TWAP	TWAP отменён	TWAP cancelado	TWAP 已取消	TWAP 취소됨	TWAP iptal edildi
TWAP ID	ID TWAP	ID TWAP	TWAP ID	TWAP ID	TWAP ID
TWAP cancel failed	Не удалось отменить TWAP	Error al cancelar TWAP	取消 TWAP 失败	TWAP 취소 실패	TWAP iptal edilemedi
Cancelled open orders	Открытые ордера отменены	Órdenes abiertas canceladas	已取消所有挂单	미체결 주문 모두 취소됨	Açık emirler iptal edildi
Cancel all failed	Не удалось отменить все	Error al cancelar todo	全部取消失败	전체 취소 실패	Tümünü iptal başarısız
No balance found for token	Баланс токена не найден	No hay saldo para este token	未找到代币余额	토큰 잔액을 찾을 수 없습니다	Token için bakiye bulunamadı
Select a Solana wallet first	Сначала выберите кошелёк Solana	Selecciona una billetera Solana primero	请先选择 Solana 钱包	먼저 Solana 지갑을 선택하세요	Önce bir Solana cüzdanı seçin
Sell amount is too small	Сумма продажи слишком мала	El monto de venta es muy pequeño	卖出数量过小	매도 수량이 너무 적습니다	Satış miktarı çok küçük
Strategies & Indicators	Стратегии и индикаторы	Estrategias e indicadores	策略与指标	전략 및 지표	Stratejiler ve Göstergeler
Lock drawings	Закрепить рисунки	Bloquear dibujos	锁定绘图	드로잉 잠금	Çizimleri kilitle
Unlock drawings	Разблокировать рисунки	Desbloquear dibujos	解锁绘图	드로잉 잠금 해제	Çizim kilidini aç
Hide drawings	Скрыть рисунки	Ocultar dibujos	隐藏绘图	드로잉 숨기기	Çizimleri gizle
Show drawings	Показать рисунки	Mostrar dibujos	显示绘图	드로잉 표시	Çizimleri göster
Clear all indicators	Очистить все индикаторы	Limpiar todos los indicadores	清除所有指标	모든 지표 지우기	Tüm göstergeleri temizle
Favorites	Избранное	Favoritos	自选	즐겨찾기	Favoriler
Remove favorite	Удалить из избранного	Quitar de favoritos	取消收藏	즐겨찾기 제거	Favoriden kaldır
No favorite markets	Нет избранных рынков	Sin mercados favoritos	暂无自选市场	즐겨찾기 마켓이 없습니다	Favori piyasa yok
Favorite market	Добавить в избранное	Marcar como favorito	收藏市场	즐겨찾기 추가	Favorilere ekle
Take Profit	Тейк-профит	Take Profit	止盈	익절	Kâr Al
Stop Loss	Стоп-лосс	Stop Loss	止损	손절	Zarar Durdur
Partial close quantity	Количество частичного закрытия	Cantidad de cierre parcial	部分平仓数量	부분 청산 수량	Kısmi kapatma miktarı
Partial close	Частичное закрытие	Cierre parcial	部分平仓	부분 청산	Kısmi kapat
Go	Применить	Ir	执行	적용	Uygula
Flags	Флаги	Opciones	标志	플래그	Bayraklar
Modify price	Изменить цену	Modificar precio	修改价格	가격 수정	Fiyatı düzenle
Modify quantity	Изменить размер	Modificar cantidad	修改数量	수량 수정	Miktarı düzenle
Trigger Px	Цена триггера	Precio gatillo	触发价	트리거 가격	Tetik Fiyatı
Pos TP/SL	TP/SL позиции	TP/SL de posición	仓位止盈止损	포지션 TP/SL	Poz TP/SL
No active triggers	Нет активных триггеров	Sin disparadores activos	暂无活跃触发单	활성 트리거 없음	Aktif tetikleyici yok
No TWAP activity	Нет активности TWAP	Sin actividad TWAP	暂无 TWAP 记录	TWAP 내역 없음	TWAP etkinliği yok
Value / Cost	Стоимость / Затраты	Valor / Costo	价值 / 成本	가치 / 원가	Değer / Maliyet
No balances loaded	Балансы не загружены	No hay saldos cargados	未加载余额	불러온 잔액 없음	Yüklenen bakiye yok
No recent fills	Нет недавних сделок	Sin ejecuciones recientes	暂无近期成交	최근 체결 없음	Son işlem yok
No funding payments	Нет выплат фандинга	Sin pagos de financiamiento	暂无资金费率记录	펀딩비 내역 없음	Fonlama ödemesi yok
Open Orders	Открытые ордера	Órdenes abiertas	当前委托	미체결 주문	Açık Emirler
Right panel	Правая панель	Panel derecho	右侧面板	우측 패널	Sağ panel
Collapse panel	Свернуть панель	Contraer panel	收起面板	패널 접기	Paneli daralt
Right toolbar	Правая панель инструментов	Barra lateral derecha	右侧工具栏	우측 도구 모음	Sağ araç çubuğu
Collapse right panel	Свернуть правую панель	Contraer panel derecho	收起右侧面板	우측 패널 접기	Sağ paneli daralt
Expand right panel	Развернуть правую панель	Expandir panel derecho	展开右侧面板	우측 패널 펼치기	Sağ paneli genişlet
Indices & Macro	Индексы и макро	Índices y macro	指数与宏观	지수 및 매크로	Endeksler ve Makro
8h	8ч	8h	8h	8h	8s
Load failed	Ошибка загрузки	Error al cargar	加载失败	불러오기 실패	Yükleme başarısız
Price Alerts	Ценовые алерты	Alertas de precio	价格提醒	가격 알림	Fiyat Alarmları
Alert condition	Условие алерта	Condición de alerta	提醒条件	알림 조건	Alarm koşulu
Cross Above	Пересечение вверх	Cruce al alza	向上突破	상향 돌파	Yukarı Kes
Cross Below	Пересечение вниз	Cruce a la baja	向下跌破	하향 돌파	Aşağı Kes
Fired	Сработал	Activada	已触发	발동됨	Tetiklendi
Delete alert	Удалить алерт	Eliminar alerta	删除提醒	알림 삭제	Alarmı sil
No active alerts	Нет активных алертов	Sin alertas activas	暂无活跃提醒	활성 알림 없음	Aktif alarm yok
Task Pulses	Сигналы задач	Pulsos de tareas	任务脉搏	태스크 펄스	Görev Sinyalleri
All Tasks	Все задачи	Todas las tareas	全部任务	모든 태스크	Tüm Görevler
No active trading tasks	Нет активных торговых задач	Sin tareas de trading activas	暂无活跃交易任务	활성 트레이딩 태스크 없음	Aktif işlem görevi yok
Clear all	Очистить всё	Limpiar todo	全部清除	모두 지우기	Tümünü temizle
Show	Показать	Mostrar	显示	표시	Göster
No active indicators	Нет активных индикаторов	Sin indicadores activos	暂无启用指标	활성 지표 없음	Aktif gösterge yok
No drawings	Нет рисунков	Sin dibujos	暂无绘图	드로잉 없음	Çizim yok
Symbol News	Новости инструмента	Noticias del símbolo	相关新闻	종목 뉴스	Sembol Haberleri
Review in Tasks	Проверить в задачах	Revisar en Tareas	在任务中查看	작업에서 검토	Görevlerde incele
No trading tasks yet	Торговых задач пока нет	Aún no hay tareas de trading	暂无交易任务	아직 거래 작업이 없습니다	Henüz alım satım görevi yok
News unavailable	Новости недоступны	Noticias no disponibles	新闻暂不可用	뉴스를 불러올 수 없습니다	Haberlere ulaşılamıyor
No recent headlines	Нет свежих заголовков	Sin titulares recientes	暂无最新快讯	최근 헤드라인 없음	Son başlık yok
Open Studio	Открыть студию	Abrir estudio	打开工作室	스튜디오 열기	Stüdyoyu Aç
Edit in Studio	Редактировать в студии	Editar en estudio	在工作室编辑	스튜디오에서 편집	Stüdyoda Düzenle
Plotted	На графике	Trazado	已加载	차트 적용됨	Grafikte
Plot	На график	Trazar	加载到图表	차트에 표시	Grafiğe Ekle
Journal Preview	Превью журнала	Vista previa del diario	日志预览	매매일지 미리보기	Günlük Önizleme
Open Journal	Открыть журнал	Abrir diario	打开日志	매매일지 열기	Günlüğü Aç
Chart Grid	Сетка графиков	Cuadrícula de gráficos	图表网格	차트 그리드	Grafik Izgarası
Terminal Layout	Макет терминала	Diseño del terminal	终端布局	터미널 레이아웃	Terminal Düzeni
Multi-Chart Sync	Синхронизация графиков	Sincronización multigráfico	多图表同步	다중 차트 동기화	Çoklu Grafik Eşitleme
Crosshair	Перекрестие	Cruz	十字线	십자선	Artı Göstergesi
Link Group	Группа связки	Grupo de enlace	联动分组	연동 그룹	Bağlantı Grubu
Book & Flow	Стакан и поток	Libro y flujo	盘口与订单流	호가 및 체결흐름	Emir Defteri ve Akış
Alerts & Tasks	Алерты и задачи	Alertas y tareas	提醒与任务	알림 및 태스크	Alarmlar ve Görevler
Object Tree	Дерево объектов	Árbol de objetos	对象树	오브젝트 트리	Nesne Ağacı
Intel & News	Аналитика и новости	Intel y noticias	情报与新闻	인텔 및 뉴스	İstihbarat ve Haberler
Templates & Settings	Шаблоны и настройки	Plantillas y ajustes	模板与设置	템플릿 및 설정	Şablonlar ve Ayarlar
Panels	Панели	Paneles	面板	패널	Paneller
Stay in drawing mode	Не выходить из режима рисования	Permanecer en modo dibujo	保持绘图模式	그리기 모드 유지	Çizim modunda kal
Undo drawing	Отменить рисунок	Deshacer dibujo	撤销绘图	그리기 실행 취소	Çizimi geri al
Redo drawing	Повторить рисунок	Rehacer dibujo	重做绘图	그리기 다시 실행	Çizimi yinele
Saved to Journal	Сохранено в журнал	Guardado en el diario	已保存至交易日志	매매일지에 저장됨	Günlüğe kaydedildi
Failed to save replay	Не удалось сохранить повтор	Error al guardar la repetición	回放保存失败	리플레이 저장 실패	Tekrar kaydedilemedi
Aggregation	Агрегация	Agregación	聚合	집계	Toplama
Price scale	Шкала цены	Escala de precios	价格刻度	가격 눈금	Fiyat ölçeği
Logarithmic	Логарифмическая	Logarítmica	对数坐标	로그 스케일	Logaritmik
Percentage	Процентная	Porcentaje	百分比	백분율	Yüzde
Invert scale	Инвертировать шкалу	Invertir escala	反转刻度	스케일 반전	Ölçeği ters çevir
Screenshot	Снимок экрана	Captura	截图	스크린샷	Ekran görüntüsü
Screenshot downloaded	Снимок сохранён	Captura descargada	截图已下载	스크린샷 다운로드됨	Ekran görüntüsü indirildi
Step 5 bars	Шаг 5 баров	Avanzar 5 velas	前进 5 根K线	5봉 이동	5 çubuk ilerlet
Cancel pending replay orders	Отменить отложенные ордера	Cancelar órdenes pendientes	取消挂单	대기 주문 취소	Bekleyen emirleri iptal et
Pend	Ожид.	Pend.	挂单	대기	Bekl.
Save to Journal	Сохранить в журнал	Guardar en el diario	保存至日志	일지에 저장	Günlüğe Kaydet
Color	Цвет	Color	颜色	색상	Renk
Dashed	Пунктир	Discontinua	虚线	점선	Kesikli
Solid	Сплошная	Sólida	实线	실선	Düz
No inputs	Нет параметров	Sin entradas	无输入参数	입력 없음	Parametre yok
Edit code	Редактировать код	Editar código	编辑代码	코드 편집	Kodu düzenle
Click Bid = Buy · Ask = Sell	Клик Bid = Покупка · Ask = Продажа	Clic Bid = Compra · Ask = Venta	点击买盘买入 · 点击卖盘卖出	매수 호가 클릭=매수 · 매도 호가 클릭=매도	Alış Tık = Al · Satış Tık = Sat
Depth	Глубина	Profundidad	深度	깊이	Derinlik
Cum	Накоп.	Acum.	累计	누적	Küm.
Bid Size	Объём Bid	Vol. Bid	买量	매수 잔량	Alış Miktarı
Ask Size	Объём Ask	Vol. Ask	卖量	매도 잔량	Satış Miktarı
Heatmap unavailable for this venue	Карта глубин недоступна	Mapa de calor no disponible	该场所热力图不可用	이 거래소에서는 히트맵을 사용할 수 없습니다	Bu borsa için ısı haritası kullanılamıyor
No heatmap levels	Нет уровней ликвидности	Sin niveles de calor	暂无流动性层级	히트맵 호가 없음	Isı haritası seviyesi yok
Liquidity	Ликвидность	Liquidez	流动性	유동성	Likidite
Strategies & Journal	Стратегии и журнал	Estrategias y diario	策略与日志	전략 및 매매일지	Stratejiler ve Günlük
Change password	Сменить пароль	Cambiar contraseña	修改密码	비밀번호 변경	Parolayı değiştir
Current password	Текущий пароль	Contraseña actual	当前密码	현재 비밀번호	Mevcut parola
Failed to change owner password.	Не удалось сменить пароль владельца.	No se pudo cambiar la contraseña del propietario.	修改所有者密码失败。	소유자 비밀번호를 변경하지 못했습니다.	Sahip parolası değiştirilemedi.
Lock now	Заблокировать сейчас	Bloquear ahora	立即锁定	지금 잠금	Şimdi kilitle
Active sessions	Активные сессии	Sesiones activas	活动会话	활성 세션	Aktif oturumlar
Sign out other sessions	Выйти из других сессий	Cerrar otras sesiones	退出其他会话	다른 세션 로그아웃	Diğer oturumlardan çık
Sign out all	Выйти везде	Cerrar todas	全部退出	모두 로그아웃	Tümünden çık
Session list unavailable	Список сессий недоступен	Lista de sesiones no disponible	会话列表不可用	세션 목록을 불러올 수 없습니다	Oturum listesi kullanılamıyor
Failed to revoke session	Не удалось отозвать сессию	No se pudo revocar la sesión	撤销会话失败	세션 폐기에 실패했습니다	Oturum iptal edilemedi
Failed to revoke sessions	Не удалось отозвать сессии	No se pudieron revocar las sesiones	撤销会话失败	세션 일괄 폐기에 실패했습니다	Oturumlar iptal edilemedi
Unlock with Passkey	Войти по Passkey	Desbloquear con Passkey	使用 Passkey 解锁	Passkey로 잠금 해제	Passkey ile kilidi aç
Open localhost	Открыть localhost	Abrir localhost	打开 localhost	localhost 열기	localhost aç
Step 2 of 2	Шаг 2 из 2	Paso 2 de 2	第 2 步，共 2 步	2 / 2단계	Adım 2 / 2
Unlock Fased and approve wallet actions with Touch ID, Face ID, Windows Hello, or a security key.	Разблокируйте Fased и подтверждайте операции кошелька с помощью Touch ID, Face ID, Windows Hello или ключа безопасности.	Desbloquea Fased y aprueba acciones de cartera con Touch ID, Face ID, Windows Hello o una llave de seguridad.	使用 Touch ID、Face ID、Windows Hello 或安全密钥解锁 Fased 并批准钱包操作。	Touch ID, Face ID, Windows Hello 또는 보안 키로 Fased 잠금을 해제하고 지갑 작업을 승인하세요.	Touch ID, Face ID, Windows Hello veya güvenlik anahtarı ile Fased kilidini açın ve cüzdan işlemlerini onaylayın.
System health	Состояние системы	Salud del sistema	系统健康	시스템 상태	Sistem sağlığı
Needs attention	Требует внимания	Requiere atención	需要关注	주의 필요	Dikkat gerekiyor
Run check	Проверить	Ejecutar prueba	运行检查	검사 실행	Kontrolü çalıştır
System health check failed.	Не удалось проверить состояние системы.	Error al comprobar la salud del sistema.	系统健康检查失败。	시스템 상태 확인에 실패했습니다.	Sistem sağlığı kontrolü başarısız oldu.
State backup failed.	Не удалось создать резервную копию.	Error al crear la copia de seguridad.	状态备份失败。	상태 백업에 실패했습니다.	Durum yedeği oluşturulamadı.
Support bundle export failed.	Не удалось выгрузить диагностический отчёт.	Error al exportar el paquete de soporte.	导出诊断包失败。	지원 번들 내보내기에 실패했습니다.	Destek paketi dışa aktarılamadı.
Platform	Платформа	Plataforma	平台	플랫폼	Platform
Uptime	Время работы	Tiempo activo	运行时间	가동 시간	Çalışma süresi
Disk free	Свободно на диске	Disco libre	可用磁盘	여유 공간	Boş disk alanı
Databases	Базы данных	Bases de datos	数据库	데이터베이스	Veritabanları
Database	База данных	Base de datos	数据库	데이터베이스	Veritabanı
WAL	WAL	WAL	WAL	WAL	WAL
Backup & diagnostics	Резервное копирование и диагностика	Respaldo y diagnóstico	备份与诊断	백업 및 진단	Yedekleme ve tanılama
Download state backup	Скачать резервную копию	Descargar respaldo	下载状态备份	상태 백업 다운로드	Durum yedeğini indir
Download support bundle	Скачать диагностику	Descargar diagnóstico	下载支持诊断包	지원 번들 다운로드	Destek paketini indir
Wallet keys are excluded from state backups. Export encrypted wallet recovery files in Wallets.	Ключи кошельков не входят в резервную копию. Экспортируйте зашифрованный файл восстановления в разделе Кошельки.	Las claves de cartera no se incluyen en el respaldo. Exporta archivos cifrados de recuperación en Carteras.	状态备份不包含钱包私钥。请在钱包页面导出加密恢复文件。	지갑 키는 상태 백업에 포함되지 않습니다. 지갑에서 암호화된 복구 파일을 내보내세요.	Cüzdan anahtarları durum yedeklerine dahil değildir. Şifreli cüzdan kurtarma dosyalarını Cüzdanlar bölümünden dışa aktarın.
Security audit log	Журнал аудита безопасности	Registro de auditoría	安全审计日志	보안 감사 로그	Güvenlik denetim günlüğü
Chain verified	Цепочка подтверждена	Cadena verificada	哈希链已验证	체인 검증됨	Zincir doğrulandı
Chain error	Ошибка цепочки	Error de cadena	链校验失败	체인 오류	Zincir hatası
No audit events recorded yet.	Событий аудита пока нет.	Aún no hay eventos de auditoría.	暂无审计记录。	기록된 감사 이벤트가 없습니다.	Henüz denetim olayı kaydedilmedi.
Core update state	Состояние обновления ядра	Estado de actualización del núcleo	核心更新状态	코어 업데이트 상태	Çekirdek güncelleme durumu
Signer update hold	Пауза обновления подписанта	Retención de actualización del firmante	签名器更新暂停	서명기 업데이트 보류	İmzalayıcı güncelleme beklemesi
Recovery required	Требуется восстановление	Recuperación requerida	需要恢复	복구 필요	Kurtarma gerekli
Restored	Восстановлено	Restaurado	已恢复	복원됨	Geri yüklendi
Failed to restore version	Не удалось восстановить версию	Error al restaurar la versión	恢复版本失败	버전 복원에 실패했습니다	Sürüm geri yüklenemedi
Applied	Применено	Aplicado	已应用	적용됨	Uygulandı
Versions	Версии	Versiones	版本	버전	Sürümler
Version history	История версий	Historial de versiones	版本历史	버전 기록	Sürüm geçmişi
Loading...	Загрузка...	Cargando...	加载中...	불러오는 중...	Yükleniyor...
Loading versions...	Загрузка версий...	Cargando versiones...	正在加载版本...	버전을 불러오는 중...	Sürümler yükleniyor...
No saved versions yet. Save script to record a snapshot.	Сохранённых версий пока нет. Сохраните скрипт, чтобы создать снимок.	Aún no hay versiones guardadas. Guarda el script para registrar una instantánea.	暂无已保存版本。保存脚本以记录快照。	저장된 버전이 없습니다. 스크립트를 저장해 스냅샷을 남기세요.	Henüz kayıtlı sürüm yok. Anlık görüntü için betiği kaydedin.
Custom dataset	Пользовательский набор данных	Conjunto de datos personalizado	自定义数据集	사용자 지정 데이터셋	Özel veri seti
Choose uploaded CSV...	Выбрать загруженный CSV...	Elegir CSV subido...	选择已上传的 CSV...	업로드된 CSV 선택...	Yüklü CSV seç...
From date	С даты	Desde fecha	开始日期	시작 날짜	Başlangıç tarihi
To date	По дату	Hasta fecha	结束日期	종료 날짜	Bitiş tarihi
Initial capital	Начальный капитал	Capital inicial	初始资金	초기 자본	Başlangıç sermayesi
Maker bps	Maker б.п.	Maker bps	Maker 基点	메이커 bps	Maker bps
Taker bps	Taker б.п.	Taker bps	Taker 基点	테이커 bps	Taker bps
Slippage bps	Проскальзывание б.п.	Deslizamiento bps	滑点基点	슬리피지 bps	Kayma bps
Funding bps/8h	Фандинг б.п./8ч	Financiación bps/8h	资金费率 bps/8h	펀딩비 bps/8h	Fonlama bps/8sa
Pyramiding	Пирамидинг	Piramidación	加仓层数	피라미딩	Piramit ekleme
Holdout %	Отложенный %	Reserva %	留出集 %	홀드아웃 %	Ayırma %
Avg MAE	Сред. MAE	MAE prom.	平均 MAE	평균 MAE	Ort. MAE
Avg MFE	Сред. MFE	MFE prom.	平均 MFE	평균 MFE	Ort. MFE
L / S	Лонг / Шорт	L / C	多 / 空	롱 / 숏	Uzun / Kısa
Plot trades on chart	Показать сделки на графике	Mostrar operaciones en el gráfico	在图表上标出交易	차트에 거래 표시	İşlemleri grafikte göster
MAE / MFE	MAE / MFE	MAE / MFE	MAE / MFE	MAE / MFE	MAE / MFE
Apply best params	Применить лучшие параметры	Aplicar mejores parámetros	应用最佳参数	최적 파라미터 적용	En iyi parametreleri uygula
Backtest	Бэктест	Backtest	回测	백테스트	Geriye dönük test
Quick jump	Быстрый переход	Salto rápido	快速跳转	빠른 이동	Hızlı geçiş
Jump to workspace, setting, or action	Перейти к разделу, настройке или действию	Ir a espacio, ajuste o acción	跳转到工作区、设置或操作	워크스페이스, 설정 또는 작업으로 이동	Çalışma alanına, ayara veya eyleme geç
Jump to workspace, setting, or action…	Перейти к разделу, настройке или действию…	Ir a espacio, ajuste o acción…	跳转到工作区、设置或操作…	워크스페이스, 설정 또는 작업으로 이동…	Çalışma alanına, ayara veya eyleme geç…
No matching commands.	Команды не найдены.	Sin comandos coincidentes.	没有匹配的命令。	일치하는 명령이 없습니다.	Eşleşen komut yok.
Run system health check	Проверить состояние системы	Comprobar salud del sistema	运行系统健康检查	시스템 상태 검사 실행	Sistem sağlığı kontrolünü çalıştır
Switch to light theme	Переключить на светлую тему	Cambiar a tema claro	切换到浅色主题	라이트 테마로 전환	Açık temaya geç
Switch to dark theme	Переключить на тёмную тему	Cambiar a tema oscuro	切换到深色主题	다크 테마로 전환	Koyu temaya geç
Refresh view	Обновить экран	Actualizar vista	刷新视图	화면 새로고침	Görünümü yenile
Load more	Загрузить ещё	Cargar más	加载更多	더 보기	Daha fazla yükle
Min urgency (%)	Мин. важность (%)	Urgencia mín. (%)	最低紧急度 (%)	최소 긴급도 (%)	Min. aciliyet (%)
On false (else)	Если ложно (else)	Si es falso (else)	为假时 (else)	거짓일 때 (else)	Yanlışsa (else)
Branch / Port	Ветка / Порт	Rama / Puerto	分支 / 端口	분기 / 포트	Dal / Port
True	Истина	Verdadero	真	참	Doğru
False	Ложь	Falso	假	거짓	Yanlış
Payload map	Карта данных	Mapa de carga útil	载荷映射	페이로드 매핑	Veri eşleme
Field key	Ключ поля	Clave del campo	字段键	필드 키	Alan anahtarı
JSONPath	JSONPath	JSONPath	JSONPath	JSONPath	JSONPath
Eval mode	Режим оценки	Modo de evaluación	评估模式	평가 모드	Değerlendirme modu
Bar close (non-repainting)	Закрытие бара (без перерисовки)	Cierre de vela (sin repintado)	收盘确认（不重绘）	봉 마감(리페인팅 없음)	Mum kapanışı (yeniden boyasız)
Live tick	Живой тик	Tick en vivo	实时 Tick	실시간 틱	Canlı tik
Fail closed	Безопасная остановка	Cierre seguro	故障闭合	안전 차단	Hata durumunda durdur
TradingView Webhook	Вебхук TradingView	Webhook de TradingView	TradingView Webhook	TradingView 웹훅	TradingView Webhook
Event filter	Фильтр событий	Filtro de eventos	事件过滤	이벤트 필터	Olay filtresi
Deploy to Tasks	Развернуть в Задачи	Desplegar en Tareas	部署到任务	작업에 배포	Görevlere Dağıt
Deploy workflow	Развернуть процесс	Desplegar flujo	部署工作流	워크플로우 배포	Akışı dağıt
Open in Tasks Composer	Открыть в конструкторе задач	Abrir en compositor de tareas	在任务编辑器中打开	작업 편집기에서 열기	Görev Düzenleyicide Aç
Execution mode	Режим исполнения	Modo de ejecución	执行模式	실행 모드	İşlem modu
Daily loss cap ($)	Лимит дневного убытка ($)	Límite de pérdida diaria ($)	单日亏损上限 ($)	일일 손실 한도 ($)	Günlük zarar sınırı ($)
Pending Approvals	Ожидающие одобрения	Aprobaciones pendientes	待审批	대기 중인 승인	Bekleyen Onaylar
No pending approvals	Нет ожидающих одобрений	Sin aprobaciones pendientes	暂无待审批项目	대기 중인 승인 없음	Bekleyen onay yok
Inbound Webhook (TradingView)	Входящий вебхук (TradingView)	Webhook entrante (TradingView)	入站 Webhook (TradingView)	인바운드 웹훅 (TradingView)	Gelen Webhook (TradingView)
Enable inbound webhook	Включить входящий вебхук	Activar webhook entrante	启用入站 Webhook	인바운드 웹훅 사용	Gelen webhooku etkinleştir
Rotate secret	Обновить секрет	Rotar secreto	轮换密钥	시크릿 재발급	Anahtarı yenile
Rotate failed	Не удалось обновить секрет	Error al rotar secreto	密钥轮换失败	시크릿 재발급 실패	Anahtar yenilenemedi
Allowed symbols	Разрешённые символы	Símbolos permitidos	允许的标的	허용된 심볼	İzin verilen semboller
Workflow order	Ордер процесса	Orden del flujo	工作流订单	워크플로우 주문	Akış emri
Maintainer-verified	Проверено мейнтейнером	Verificado por mantenedor	维护者已验证	메인테이너 검증됨	Bakımcı onaylı
Package Inspector	Инспектор пакета	Inspector de paquete	包检查器	패키지 검사기	Paket İnceleyici
Diff vs local	Сравнение с локальным	Diferencia con local	与本地对比	로컬과 비교	Yerel ile fark
Diff vs previous	Сравнение с предыдущим	Diferencia con anterior	与上一版本对比	이전 버전과 비교	Öncekiyle fark
Raw payload	Исходный код	Carga útil sin procesar	原始载荷	원본 페이로드	Ham veri
Author key	Ключ автора	Clave del autor	作者密钥	작성자 키	Yazar anahtarı
Maintainer key	Ключ мейнтейнера	Clave del mantenedor	维护者密钥	메인테이너 키	Bakımcı anahtarı
No changes detected	Изменения не обнаружены	No se detectaron cambios	未检测到变更	변경 사항이 없습니다	Değişiklik algılanmadı
4-Gate Verified	Проверено 4-Gate	Verificado 4-Gate	4-Gate 已验证	4-Gate 검증됨	4-Gate Onaylı
80 tools	80 инстр.	80 herram.	80 工具	80 도구	80 araç
Attach chart	Прикрепить график	Adjuntar gráfico	附加图表	차트 첨부	Grafik ekle
Chart attached	График прикреплён	Gráfico adjuntado	已附加图表	차트 첨부됨	Grafik eklendi
Log trade	Записать сделку	Registrar operación	记录交易	거래 기록	İşlem kaydet
Previous month	Предыдущий месяц	Mes anterior	上个月	이전 달	Önceki ay
Next month	Следующий месяц	Mes siguiente	下个月	다음 달	Sonraki ay
Today	Сегодня	Hoy	今天	오늘	Bugün
Avg MAE / MFE	Сред. MAE / MFE	MAE / MFE prom.	平均 MAE / MFE	평균 MAE / MFE	Ort. MAE / MFE
R-multiple distribution	Распределение по R	Distribución por R	R 倍数分布	R-배수 분포	R-katı dağılımı
Streaks	Серии	Rachas	连胜/连亏	연속 기록	Seriler
Time of day (UTC)	Время суток (UTC)	Hora del día (UTC)	时段分析 (UTC)	시간대별 (UTC)	Günün saati (UTC)
active hours	активных ч.	horas activas	活跃小时	활성 시간	aktif saat
No hourly data yet.	Почасовых данных пока нет.	Sin datos horarios aún.	暂无分时数据。	시간대별 데이터가 없습니다.	Henüz saatlik veri yok.
Deleted	Удалено	Eliminado	已删除	삭제됨	Silindi
Exit price	Цена выхода	Precio de salida	平仓价格	청산 가격	Çıkış fiyatı
Lesson	Урок	Lección	经验教训	교훈	Ders
Screenshots	Скриншоты	Capturas	截图	스크린샷	Ekran görüntüleri
Attach image	Прикрепить фото	Adjuntar imagen	附加图片	이미지 첨부	Görsel ekle
Replay on chart	Повтор на графике	Repetir en gráfico	在图表重放	차트에서 리플레이	Grafikte oynat
Share card	Карточка сделки	Tarjeta para compartir	分享卡片	공유 카드	Paylaşım kartı
Trade logged	Сделка записана	Operación registrada	交易已记录	거래가 기록됨	İşlem kaydedildi
Buy / Long	Покупка / Лонг	Compra / Largo	买入 / 做多	매수 / 롱	Alış / Long
Sell / Short	Продажа / Шорт	Venta / Corto	卖出 / 做空	매도 / 숏	Satış / Short
Net PnL (USD)	Чистый PnL (USD)	PnL neto (USD)	净盈亏 (USD)	순손익 (USD)	Net PnL (USD)
Fee (USD)	Комиссия (USD)	Comisión (USD)	手续费 (USD)	수수료 (USD)	Ücret (USD)
Key takeaway	Главный вывод	Conclusión clave	核心总结	핵심 교훈	Ana çıkarım
Symbol, entry price, and quantity are required	Нужны символ, цена входа и объём	Se requieren símbolo, precio de entrada y cantidad	需要填写交易对、入场价和数量	심볼, 진입가, 수량이 필요합니다	Sembol, giriş fiyatı ve miktar gereklidir
Replay	Повтор	Repetición	回放	리플레이	Tekrar Oynat
Inbox	Входящие	Bandeja	收件箱	받은함	Gelen kutusu
Rules & Alerts	Правила и оповещения	Reglas y alertas	规则与提醒	규칙 및 알림	Kurallar ve uyarılar
Webhooks	Вебхуки	Webhooks	Webhooks	웹훅	Webhooklar
Shortcuts	Горячие клавиши	Atajos	快捷键	단축키	Kısayollar
Open full inbox	Открыть все уведомления	Abrir bandeja completa	打开完整收件箱	전체 받은함 열기	Tam gelen kutusunu aç
Search notifications	Поиск уведомлений	Buscar notificaciones	搜索通知	알림 검색	Bildirimlerde ara
Submitting…	Отправка…	Enviando…	提交中…	제출 중…	Gönderiliyor…
Cancelling…	Отмена…	Cancelando…	取消中…	취소 중…	İptal ediliyor…
Fast Swap	Быстрый обмен	Intercambio rápido	极速兑换	빠른 스왑	Hızlı Takas
Expand indicators	Развернуть индикаторы	Expandir indicadores	展开指标	지표 펼치기	Göstergeleri genişlet
Collapse indicators	Свернуть индикаторы	Contraer indicadores	折叠指标	지표 접기	Göstergeleri daralt
Add category	Добавить категорию	Añadir categoría	添加分类	카테고리 추가	Kategori ekle
Reset default watchlist	Сбросить список по умолчанию	Restablecer lista predeterminada	重置默认自选	기본 관심목록 초기화	Varsayılan listeyi sıfırla
Toggle Chg or Volume column	Переключить колонку Изм. / Объём	Alternar columna Cambio o Volumen	切换涨跌额或成交量列	변동 또는 거래량 열 전환	Değişim veya Hacim sütununu değiştir
Chg	Изм.	Var.	涨跌	변동	Değ.
Chg%	Изм.%	Var.%	涨跌幅	변동%	Değ.%
Category name	Название категории	Nombre de categoría	分类名称	카테고리 이름	Kategori adı
Add to	Добавить в	Añadir a	添加到	추가 대상	Ekle:
Solana token mint address	Адрес mint токена Solana	Dirección mint del token Solana	Solana 代币 Mint 地址	Solana 토큰 민트 주소	Solana token mint adresi
Custom symbol	Пользовательский тикер	Símbolo personalizado	自定义代码	사용자 지정 심볼	Özel sembol
OHLCV CSV rows	Строки OHLCV CSV	Filas OHLCV CSV	OHLCV CSV 行	OHLCV CSV 행	OHLCV CSV satırları
Stocks	Акции	Acciones	股票	주식	Hisseler
Forex	Форекс	Divisas	外汇	외환	Döviz
Commodities	Сырьё	Materias primas	大宗商品	원자재	Emtialar
Indices	Индексы	Índices	指数	지수	Endeksler
Top Traded	Топ объёма	Más operados	交易榜	거래 상위	En Çok İşlem Görenler
Bridged	Мостовые	Puenteados	跨链资产	브리지	Köprülenmiş
Memes	Мемы	Memes	迷因币	밈코인	Meme Tokenlar
Token category	Категория токенов	Categoría de tokens	代币分类	토큰 카테고리	Token kategorisi
Price / 24h	Цена / 24ч	Precio / 24h	价格 / 24h	가격 / 24시간	Fiyat / 24s
Builder fee	Комиссия билдера	Comisión de builder	Builder 费率	빌더 수수료	Builder ücreti
Covers native Perps, Spot & all HIP-3 (xyz) markets	Покрывает бессрочные, спот и все HIP-3 (xyz) рынки	Cubre futuros perpetuos, spot y todos los mercados HIP-3 (xyz)	涵盖原生永续、现货及所有 HIP-3 (xyz) 市场	네이티브 무기한, 현물 및 모든 HIP-3 (xyz) 마켓에 적용	Yerel sürekli, spot ve tüm HIP-3 (xyz) piyasalarını kapsar
Builder fee approved	Комиссия билдера одобрена	Comisión de builder aprobada	Builder 费率已批准	빌더 수수료 승인됨	Builder ücreti onaylandı
Builder fee verified	Комиссия билдера подтверждена	Comisión de builder verificada	Builder 费率已验证	빌더 수수료 확인됨	Builder ücreti doğrulandı
Could not verify builder fee	Не удалось проверить комиссию билдера	No se pudo verificar la comisión de builder	无法验证 Builder 费率	빌더 수수료를 확인할 수 없습니다	Builder ücreti doğrulanamadı
Story analysis failed	Не удалось проанализировать сюжет	Error al analizar la historia	新闻分析失败	스토리 분석 실패	Haber analizi başarısız oldu
Fast	Быстрый	Rápido	快讯	고속	Hızlı
Analyze Story	Анализ сюжета	Analizar historia	分析新闻	스토리 분석	Haberi Analiz Et
Desk presets	Пресеты деска	Preajustes de mesa	交易台预设	데스크 프리셋	Masa ön ayarları
Catalyst	Катализатор	Catalizador	催化剂	촉매제	Katalizör
Hide opinion & archive	Скрыть мнения и архив	Ocultar opinión y archivo	隐藏观点与历史	의견 및 과거 기사 숨기기	Görüş ve arşivi gizle
Analyzing…	Анализ…	Analizando…	分析中…	분석 중…	Analiz ediliyor…
Aligned	Совпадает	Alineado	一致	일치	Uyumlu
Diverging	Расхождение	Divergente	背离	괴리	Ayrışan
Wires	Ленты	Agencias	权威快讯	통신사	Ajanslar
Social	Соцсети	Social	社媒	소셜	Sosyal
No stories synced yet for this window.	За этот период сюжеты ещё не синхронизированы.	Aún no hay historias sincronizadas para esta ventana.	此时间窗口内尚未同步新闻。	이 기간에 동기화된 스토리가 아직 없습니다.	Bu zaman aralığı için henüz haber senkronize edilmedi.
4D Sentiment	4D-настроения	Sentimiento 4D	4D 情绪	4D 센티먼트	4D Duyarlılık
Tone	Тон	Tono	语调	어조	Ton
Market Reaction	Реакция рынка	Reacción del mercado	市场反应	시장 반응	Piyasa Tepkisi
Crowd Odds	Шансы рынка	Cuotas	预测赔率	예측 확률	Tahmin Oranları
Velocity Z	Скорость Z	Velocidad Z	速度 Z	속도 Z	Hız Z
Alignment	Согласованность	Alineación	一致性	정합성	Uyum
Wires vs Social	Ленты vs Соцсети	Agencias vs Social	权威 vs 社媒	통신사 vs 소셜	Ajanslar vs Sosyal
Market Tape	Лента тикеров	Cinta de mercado	行情快讯	마켓 테이프	Piyasa Bandı
No tickers mentioned yet.	Тикеры пока не упомянуты.	Aún no se mencionan tickers.	暂未提及标的。	아직 언급된 티커가 없습니다.	Henüz bahsedilen sembol yok.
Catalyst Heatmap	Карта катализаторов	Mapa de catalizadores	催化剂热力图	촉매제 히트맵	Katalizör Isı Haritası
No active catalysts.	Нет активных катализаторов.	Sin catalizadores activos.	暂无活跃催化剂。	활성 촉매제가 없습니다.	Aktif katalizör yok.
Story Velocity Matrix	Матрица скорости сюжетов	Matriz de velocidad	新闻速度矩阵	스토리 속도 매트릭스	Haber Hız Matrisi
No clustered stories yet.	Сгруппированных сюжетов пока нет.	Aún no hay historias agrupadas.	暂无聚类新闻。	아직 클러스터링된 스토리가 없습니다.	Henüz gruplanmış haber yok.
Prediction Delta Rail	Сдвиги прогнозов	Cambios en predicciones	预测赔率异动	예측 변동 레일	Tahmin Değişim Şeridi
No prediction deltas yet.	Изменений прогнозов пока нет.	Aún no hay cambios de predicción.	暂无预测异动。	예측 변동 데이터가 없습니다.	Henüz tahmin değişimi yok.
Narrative Breadth	Широта нарративов	Amplitud narrativa	叙事广度	내러티브 확산도	Anlatı Genişliği
No breadth data yet.	Данных по широте пока нет.	Aún no hay datos de amplitud.	暂无广度数据。	확산도 데이터가 없습니다.	Henüz genişlik verisi yok.
Failed to load news settings	Не удалось загрузить настройки новостей	Error al cargar ajustes de noticias	加载新闻设置失败	뉴스 설정을 불러오지 못했습니다	Haber ayarları yüklenemedi
Pack update failed	Не удалось обновить пакет	Error al actualizar el paquete	更新源包失败	팩 업데이트 실패	Paket güncellenemedi
Stage-2 triage saved	Настройки триажа Stage-2 сохранены	Triaje Stage-2 guardado	Stage-2 筛选配置已保存	Stage-2 분류 설정이 저장되었습니다	Stage-2 eleme ayarları kaydedildi
Failed to save triage settings	Не удалось сохранить настройки триажа	Error al guardar ajustes de triaje	保存筛选配置失败	분류 설정 저장 실패	Eleme ayarları kaydedilemedi
members	участников	miembros	成员	멤버	üye
Audit failed	Ошибка аудита	Error en auditoría	审计失败	감사 실패	Denetim başarısız
Curated Source Packs	Готовые пакеты источников	Paquetes de fuentes	精选新闻源包	큐레이션 소스 팩	Seçili Kaynak Paketleri
Disable pack	Отключить пакет	Desactivar paquete	停用源包	팩 비활성화	Paketi kapat
Enable pack	Включить пакет	Activar paquete	启用源包	팩 활성화	Paketi aç
Stage-2 Local LLM Triage	Локальный LLM-триаж Stage-2	Triaje LLM local Stage-2	Stage-2 本地 LLM 筛选	Stage-2 로컬 LLM 분류	Stage-2 Yerel LLM Eleme
Enable Stage-2 LLM Triage	Включить LLM-триаж Stage-2	Activar triaje LLM Stage-2	启用 Stage-2 LLM 筛选	Stage-2 LLM 분류 활성화	Stage-2 LLM Elemeyi Etkinleştir
Loopback Endpoint	Локальный эндпоинт	Endpoint local	本地回环地址	로컬 루프백 엔드포인트	Yerel Uç Nokta
Cloud Escalate ≥	Облачная эскалация ≥	Escalar a nube ≥	云端升级阈值 ≥	클라우드 에스컬레이션 ≥	Buluta Yükselt ≥
Cloud escalate	Облачная эскалация	Escalar a nube	升级至云端	클라우드 에스컬레이션	Buluta yükselt
List ID	ID списка	ID de lista	列表 ID	리스트 ID	Liste Kimliği
Bearer Token	Bearer-токен	Token Bearer	Bearer 令牌	Bearer 토큰	Bearer Anahtarı
Audit ($0)	Аудит ($0)	Auditar ($0)	审计 ($0)	감사 ($0)	Denetle ($0)
Source Alpha Scorecard	Рейтинг альфы источников	Puntuación alfa de fuentes	新闻源 Alpha 评分表	소스 알파 스코어카드	Kaynak Alfa Karnesi
Lane	Канал	Carril	通道	레인	Kanal
Items	Записи	Elementos	条目	항목	Öğe
First	Первыми	Primero	首发	최초	İlk
Median Lag	Мед. лаг	Retraso med.	中位延迟	중앙 지연	Ort. Gecikme
Corrob	Подтв.	Corrob.	印证率	교차확인	Doğrulama
Sync feeds to populate empirical source lag and corroboration metrics.	Синхронизируйте ленты для расчёта задержки и подтверждений источников.	Sincroniza las fuentes para calcular métricas de retraso y corroboración.	同步新闻源以生成来源延迟与交叉印证指标。	피드를 동기화하면 소스 지연 및 교차 확인 지표가 집계됩니다.	Kaynak gecikme ve doğrulama metriklerini doldurmak için akışları senkronize edin.
Live Mainnet Trading	Реальная торговля в Mainnet	Trading real en Mainnet	主网实盘交易	메인넷 실거래	Canlı Mainnet İşlemleri
Locked by CLI	Заблокировано CLI	Bloqueado por CLI	CLI 已锁定	CLI에서 잠김	CLI ile Kilitli
Enabled (CLI)	Включено (CLI)	Activado (CLI)	已启用（CLI）	활성화됨 (CLI)	Etkin (CLI)
Update failed	Ошибка обновления	Error de actualización	更新失败	업데이트 실패	Güncelleme başarısız
Lock Mainnet	Заблокировать Mainnet	Bloquear Mainnet	锁定主网	메인넷 잠금	Mainnet'i Kilitle
Enable Live Mainnet	Включить Mainnet	Activar Mainnet	启用主网实盘	메인넷 실거래 활성화	Canlı Mainnet'i Etkinleştir
I understand real Mainnet funds can be executed within my wallet limits.	Я понимаю, что реальные средства в Mainnet могут использоваться в пределах лимитов кошелька.	Entiendo que se pueden ejecutar fondos reales en Mainnet dentro de los límites de mi cartera.	我了解主网真实资金可在我的钱包限额内执行交易。	지갑 한도 내에서 실제 메인넷 자금이 집행될 수 있음을 이해합니다.	Cüzdan limitlerim dahilinde gerçek Mainnet fonlarının kullanılabileceğini anlıyorum.
Min credibility	Мин. надёжность	Credibilidad mín.	最低可信度	최소 신뢰도	Min. güvenilirlik
Min shift %	Мин. сдвиг %	Cambio mín. %	最小变动 %	최소 변동 %	Min. değişim %
Query	Запрос	Consulta	查询	검색어	Sorgu
Min publishers	Мин. источников	Mín. fuentes	最少来源数	최소 출처 수	Min. kaynak
Max age (s)	Макс. возраст (с)	Edad máx. (s)	最大时效 (秒)	최대 경과 (초)	Maks. yaş (sn)
Max Yes prob	Макс. вер. Yes	Prob. Sí máx.	最高 Yes 概率	최대 Yes 확률	Maks. Evet olas.
Max ATR mult	Макс. ATR множ.	Múlt. ATR máx.	最大 ATR 倍数	최대 ATR 배수	Maks. ATR çarpanı
Min CVD USD	Мин. CVD USD	CVD mín. USD	最小 CVD USD	최소 CVD USD	Min. CVD USD
Min materiality	Мин. значимость	Relevancia mín.	最低重要性	최소 중요도	Min. önem
Skeptic veto	Вето скептика	Veto escéptico	质疑者否决	회의론자 거부권	Şüpheci vetosu
Risk mode	Режим риска	Modo de riesgo	风控模式	리스크 모드	Risk modu
Flatten symbol	Закрыть символ	Cerrar símbolo	平仓该标的	심볼 청산	Sembolü kapat
Tighten stops	Подтянуть стопы	Ajustar stops	收紧止损	손절 축소	Stopları daralt
Pause bots	Пауза ботов	Pausar bots	暂停机器人	봇 일시정지	Botları duraklat
Dead-man's switch armed (auto-renewing)	Аварийная отмена активна (автопродление)	Interruptor de seguridad armado (autorenovación)	死人开关已启用（自动续期）	데드맨 스위치 활성화됨 (자동 갱신)	Ölü adam anahtarı etkin (otomatik yenilenen)
Deposit / Withdraw	Пополнение / Вывод	Depositar / Retirar	充值 / 提现	입금 / 출금	Yatır / Çek
Subaccount / Vault	Субаккаунт / Сейф	Subcuenta / Bóveda	子账户 / 金库	서브계정 / 볼트	Alt Hesap / Kasa
External Vault 0x…	Внешний сейф 0x…	Bóveda externa 0x…	外部金库 0x…	외부 볼트 0x…	Harici Kasa 0x…
Auto-renewing dead-man's switch active; click to clear	Автопродлеваемая аварийная отмена активна; нажмите, чтобы отключить	Interruptor de seguridad activo; haz clic para desactivar	自动续期死人开关已激活；点击清除	자동 갱신 데드맨 스위치 활성; 클릭하여 해제	Otomatik yenilenen ölü adam anahtarı etkin; kaldırmak için tıklayın
Arm 5m auto-renewing dead-man's switch	Включить автопродлеваемую аварийную отмену (5 мин)	Activar interruptor de seguridad de 5m con autorenovación	启用 5 分钟自动续期死人开关	5분 자동 갱신 데드맨 스위치 활성화	5dk otomatik yenilenen ölü adam anahtarını etkinleştir
DMS	DMS	DMS	DMS	DMS	DMS
Rand	Случ.	Aleat.	随机	랜덤	Rastg.
Avail	Доступно	Disp.	可用	가용	Kullanılabilir
Transfer	Перевод	Transferir	划转	이체	Transfer
Market ID	ID рынка	ID de mercado	市场 ID	마켓 ID	Piyasa Kimliği
Max spread %	Макс. спред %	Spread máx. %	最大价差 %	최대 스프레드 %	Maks. makas %
Data only	Только данные	Solo datos	仅数据	데이터 전용	Yalnızca veri
Polymarket CLOB Order	Ордер Polymarket CLOB	Orden Polymarket CLOB	Polymarket CLOB 订单	Polymarket CLOB 주문	Polymarket CLOB Emri
Hydrating CLOB & rules…	Загрузка книги и правил…	Cargando libro y reglas…	正在加载盘口与规则…	호가창 및 규칙 불러오는 중…	CLOB ve kurallar yükleniyor…
Rule audit passed	Аудит правил пройден	Auditoría de reglas aprobada	规则审计通过	규칙 감사 통과	Kural denetimi geçti
Rule audit veto	Вето аудита правил	Veto de auditoría de reglas	规则审计否决	규칙 감사 거부	Kural denetimi vetosu
Resolution rules	Правила расчёта	Reglas de resolución	结算规则	정산 규칙	Sonuçlandırma kuralları
EVM Signing Wallet	EVM-кошелёк для подписи	Cartera EVM de firma	EVM 签名钱包	EVM 서명 지갑	EVM İmza Cüzdanı
No EVM trading wallet	Нет торгового EVM-кошелька	Sin cartera EVM de trading	无 EVM 交易钱包	EVM 트레이딩 지갑 없음	EVM işlem cüzdanı yok
Recent Orders	Недавние ордера	Órdenes recientes	最近订单	최근 주문	Son Emirler
Enter a positive USD amount.	Введите положительную сумму в USD.	Introduce un importe en USD positivo.	请输入大于 0 的美元金额。	양수 USD 금액을 입력하세요.	Pozitif bir USD tutarı girin.
Select an EVM trading wallet for live execution.	Выберите торговый EVM-кошелёк для реального исполнения.	Selecciona una cartera EVM de trading para ejecución real.	请选择用于实盘执行的 EVM 交易钱包。	실거래 집행을 위한 EVM 트레이딩 지갑을 선택하세요.	Canlı işlem için bir EVM işlem cüzdanı seçin.
Limit Price	Лимитная цена	Precio límite	限价	지정가	Limit Fiyat
Token Security Audit	Аудит безопасности токена	Auditoría de seguridad del token	代币安全审计	토큰 보안 감사	Token Güvenlik Denetimi
Refresh audit	Обновить аудит	Actualizar auditoría	刷新审计	감사 새로고침	Denetimi yenile
Mint Auth	Эмиссия	Autoridad Mint	铸币权限	발행 권한	Basım Yetkisi
Freeze Auth	Заморозка	Autoridad Freeze	冻结权限	동결 권한	Dondurma Yetkisi
LP Locked	Блок LP	LP Bloqueado	LP 锁定	LP 잠금	LP Kilitli
Top 10	Топ 10	Top 10	前 10 持仓	상위 10	İlk 10
Dev %	Разраб. %	Dev %	开发者 %	개발자 %	Geliştirici %
Bundled	Бандлы	Agrupado	捆绑	번들	Paketli
Revoked	Отозвана	Revocada	已撤销	폐기됨	İptal Edildi
Detected	Обнаружено	Detectado	已检测到	감지됨	Tespit Edildi
Extensions	Расширения	Extensiones	扩展	확장	Uzantılar
Fixed	Фикс.	Fijo	固定	고정	Sabit
% of balance	% баланса	% del saldo	余额 %	잔액 %	Bakiyenin %
Paper Spot	Бумажный спот	Spot Papel	模拟现货	페이퍼 스팟	Paper Spot
Avg	Средн.	Prom.	均价	평균	Ort.
Yes	Да	Sí	是	예	Evet
No	Нет	No	否	아니요	Hayır
Swap Simulation Preview	Предпросмотр симуляции свопа	Vista previa de simulación de swap	兑换模拟预览	스왑 시뮬레이션 미리보기	Takas Simülasyon Önizlemesi
Approve & Sign	Подтвердить и подписать	Aprobar y firmar	批准并签名	승인 및 서명	Onayla ve İmzala
Token-2022	Token-2022	Token-2022	Token-2022	Token-2022	Token-2022
SPL	SPL	SPL	SPL	SPL	SPL
Zero-AI	Без ИИ	Sin IA	无 AI	무AI	YZ'siz
AI Prompt	ИИ-промпт	Prompt IA	AI 提示词	AI 프롬프트	YZ İstemi
Rule Audit	Аудит правил	Auditoría reglas	规则审计	규칙 감사	Kural Denetimi
Paper replay · Ready for review	Симуляция · К проверке	Simulación · Lista para revisión	模拟回放 · 待审核	모의 재생 · 검토 대기	Simülasyon · İncelemeye hazır
Paper replay · Setup required	Симуляция · Нужна настройка	Simulación · Requiere configuración	模拟回放 · 需要设置	모의 재생 · 설정 필요	Simülasyon · Ayar gerekli
Paper replay · Unsupported	Симуляция · Не поддерживается	Simulación · No compatible	模拟回放 · 不支持	모의 재생 · 지원되지 않음	Simülasyon · Desteklenmiyor
Paper Proof	Бумажное док-во	Prueba Paper	模拟盘证明	모의투자 증명	Paper Kanıtı
Forked	Форк	Fork	已复刻	포크됨	Çatallandı
Fork	Форкнуть	Fork	复刻	포크	Çatalla
Forked from	Форк от	Fork de	复刻自	포크 원본	Çatal kaynağı
Bind & Review	Привязка и проверка	Vincular y revisar	绑定与复核	바인딩 및 검토	Bağla ve İncele
Paper · Draft · Manual	Бумаж. · Черновик · Ручной	Paper · Borrador · Manual	模拟 · 草稿 · 手动	모의 · 초안 · 수동	Paper · Taslak · Manuel
Max Spend $	Макс. трата $	Gasto máx. $	最大投入 $	최대 지출 $	Maks. Harcama $
Daily Loss Cap $	Лимит потерь/день $	Tope pérdida/día $	日亏损上限 $	일일 손실 한도 $	Günlük Kayıp Limiti $
Failed to fork package	Не удалось форкнуть пакет	Error al hacer fork del paquete	复刻包失败	패키지 포크 실패	Paket çatallanamadı
Event Study	Анализ событий	Estudio de eventos	事件研究	이벤트 스터디	Olay Analizi
Auto-triage breaking	Авто-разбор срочных	Triaje automático	自动筛选突发	속보 자동 분류	Son dakika oto-ayıklama
Event study failed	Ошибка анализа событий	Error en estudio de eventos	事件研究失败	이벤트 스터디 실패	Olay analizi başarısız
Slip bps	Проск. bps	Desl. bps	滑点 bps	슬리피지 bps	Kayma bps
Fee bps	Комис. bps	Tarifa bps	费率 bps	수수료 bps	Ücret bps
Running...	Выполняется…	Ejecutando…	运行中…	실행 중…	Çalışıyor…
Run Study	Запустить анализ	Ejecutar estudio	运行研究	스터디 실행	Analizi Çalıştır
Zero-Lookahead	Без заглядывания	Sin lookahead	零前瞻验证	미래참조 없음	İleri Bakışsız
Evaluated	Оценено	Evaluados	已评估	평가됨	Değerlendirilen
Skipped (no received_at)	Пропущено (нет received_at)	Omitidos (sin received_at)	已跳过(无 received_at)	건너뜀(received_at 없음)	Atlanan (received_at yok)
Brier	Брайер	Brier	Brier	Brier	Brier
Forward Returns	Форвардная доходность	Retornos futuros	前瞻收益	선행 수익률	İleri Getiriler
Horizon	Горизонт	Horizonte	周期	기간	Ufuk
Samples	Выборка	Muestras	样本数	표본	Örnekler
Hit Rate	Точность	Tasa acierto	胜率	적중률	İsabet Oranı
Avg Return	Ср. доходность	Retorno prom.	平均收益	평균 수익률	Ort. Getiri
Net Return	Чист. доходность	Retorno neto	净收益	순수익률	Net Getiri
Story Samples	Примеры сюжетов	Muestras de noticias	新闻样本	스토리 표본	Haber Örnekleri
Story	Сюжет	Noticia	新闻	스토리	Haber
Run a strict post-received_at event study against recorded candles.	Запустите строгий анализ после received_at по записанным свечам.	Ejecuta un estudio estricto post-received_at sobre velas registradas.	基于本地记录的 K 线运行严格按 received_at 锚定的事件研究。	기록된 캔들을 기준으로 엄격한 received_at 이후 이벤트 스터디를 실행하세요.	Kaydedilmiş mumlar üzerinde sıkı received_at sonrası olay analizi çalıştırın.
Live Delayed Outcome Checkpoints	Отложенные контрольные точки	Puntos de control de resultados	实时延迟结果检查点	실시간 지연 결과 체크포인트	Canlı Gecikmeli Sonuç Kontrolleri
No delayed outcome checkpoints recorded yet.	Отложенные контрольные точки ещё не записаны.	Aún no hay puntos de control de resultados.	尚未记录延迟结果检查点。	아직 기록된 지연 결과 체크포인트가 없습니다.	Henüz gecikmeli sonuç kontrol noktası kaydedilmedi.
Halt	Остановка торгов	Pausa	停牌	거래정지	İşlem Durdurma
Listing	Листинг	Listado	上币/上市	상장	Listeleme
Central Bank	Центробанк	Banco Central	央行	중앙은행	Merkez Bankası
Exploit	Эксплойт	Exploit	漏洞攻击	익스플로잇	İstismar
Clear TP/SL	Очистить TP/SL	Borrar TP/SL	清除止盈止损	TP/SL 지우기	TP/SL Temizle
Replace TP/SL	Заменить TP/SL	Reemplazar TP/SL	替换止盈止损	TP/SL 교체	TP/SL Değiştir
TP/SL cleared	TP/SL очищен	TP/SL borrado	止盈止损已清除	TP/SL이 지워졌습니다	TP/SL temizlendi
Sizing side	Сторона расчёта	Lado de cálculo	计价方向	수량 기준 방향	Boyutlandırma yönü
Est. Fee / Slip	Комис. / Проск.	Comis. / Desliz.	预估费用 / 滑点	예상 수수료 / 슬리피지	Tah. Ücret / Kayma
Iso	Изол	Aisl	逐仓	격리	İzole
slices	срезов	cortes	切片	슬라이스	dilim
Click price to load ticket	Нажмите цену для ордера	Haz clic en precio para cargar	点击价格载入下单	가격 클릭으로 주문 입력	Emre yüklemek için fiyata tıklayın
Margin Used	Исп. маржа	Margen usado	已用保证金	사용 마진	Kullanılan Teminat
Margin Ratio	Коэф. маржи	Ratio de margen	保证金率	마진 비율	Teminat Oranı
SOL Value	Стоимость SOL	Valor SOL	SOL 价值	SOL 가치	SOL Değeri
Cross Lev	Кросс-плечо	Apalanc. cruzado	全仓杠杆	교차 레버리지	Çapraz Kald.
Maint. Margin	Подд. маржа	Margen mant.	维持保证金	유지 마진	Sürd. Teminat
Enter TP or SL	Введите TP или SL	Ingresa TP o SL	请输入止盈或止损	TP 또는 SL 입력	TP veya SL girin
Limit @	Лимит @	Límite @	限价 @	지정가 @	Limit @
Limit close price	Цена лимитного закрытия	Precio de cierre límite	限价平仓价格	지정가 청산 가격	Limit kapanış fiyatı
Mkt	Рын.	Mdo	市价	시장가	Piy.
Payments	Выплаты	Pagos	结算次数	지급 횟수	Ödemeler
Net Funding	Чист. фандинг	Financ. neto	净资金费	순 펀딩	Net Fonlama
Orderflow & Layers	Поток и слои	Flujo y capas	订单流与图层	오더플로우 및 레이어	Emir Akışı ve Katmanlar
No editable parameters	Нет настраиваемых параметров	Sin parámetros editables	无可编辑参数	편집 가능한 매개변수 없음	Düzenlenebilir parametre yok
Open in Studio	Открыть в студии	Abrir en estudio	在工作室打开	스튜디오에서 열기	Stüdyoda Aç
Move up	Поднять	Subir	上移	위로 이동	Yukarı taşı
Move down	Опустить	Bajar	下移	아래로 이동	Aşağı taşı
CLOB Key Ready	Ключ CLOB готов	Clave CLOB lista	CLOB 密钥就绪	CLOB 키 준비됨	CLOB Anahtarı Hazır
Derive CLOB Key	Получить ключ CLOB	Derivar clave CLOB	派生 CLOB 密钥	CLOB 키 생성	CLOB Anahtarı Türet
Deriving…	Получение…	Derivando…	正在派生…	생성 중…	Türetiliyor…
CLOB L2 API key required	Требуется API-ключ CLOB L2	Se requiere clave API CLOB L2	需要 CLOB L2 API 密钥	CLOB L2 API 키 필요	CLOB L2 API anahtarı gerekli
Sync open orders	Синхронизировать открытые ордера	Sincronizar órdenes abiertas	同步挂单	미체결 주문 동기화	Açık emirleri eşitle
Open orders synced	Открытые ордера синхронизированы	Órdenes abiertas sincronizadas	已同步挂单	미체결 주문 동기화됨	Açık emirler eşitlendi
Order cancelled	Ордер отменён	Orden cancelada	订单已取消	주문이 취소되었습니다	Emir iptal edildi
Checking Polygon…	Проверка Polygon…	Comprobando Polygon…	正在检查 Polygon…	Polygon 확인 중…	Polygon kontrol ediliyor…
Low POL gas	Мало POL для газа	Poco POL para gas	POL Gas 余额不足	POL 가스 부족	Düşük POL gazı
Insufficient pUSD	Недостаточно pUSD	pUSD insuficiente	pUSD 余额不足	pUSD 잔액 부족	Yetersiz pUSD
Swap USDC → USDC.e	Обменяйте USDC → USDC.e	Cambiar USDC → USDC.e	兑换 USDC → USDC.e	USDC → USDC.e 스왑	USDC → USDC.e takas et
Approvals Ready	Разрешения готовы	Aprobaciones listas	合约授权就绪	컨트랙트 승인 완료	Onaylar Hazır
Approvals needed	Нужны разрешения	Se requieren aprobaciones	需要合约授权	컨트랙트 승인 필요	Onay gerekli
Approve USDC.e & CTF	Одобрить USDC.e и CTF	Aprobar USDC.e y CTF	授权 USDC.e 与 CTF	USDC.e 및 CTF 승인	USDC.e ve CTF Onayla
Approving…	Одобрение…	Aprobando…	正在授权…	승인 중…	Onaylanıyor…
Polygon approvals submitted	Разрешения Polygon отправлены	Aprobaciones en Polygon enviadas	Polygon 授权已提交	Polygon 승인 제출됨	Polygon onayları gönderildi
Orderbook Depth	Глубина стакана	Profundidad del libro	订单簿深度	호가창 깊이	Emir Defteri Derinliği
Account Mode	Режим аккаунта	Modo de cuenta	账户模式	계정 모드	Hesap Modu
Proxy	Прокси	Proxy	代理	프록시	Proxy
Safe	Safe	Safe	Safe 多签	Safe	Safe
Funder Address	Адрес фондера	Dirección financiadora	资金方地址	자금 제공 주소	Fonlayıcı Adresi
Fund Polygon	Пополнить Polygon	Fondear Polygon	充值 Polygon	Polygon 입금	Polygon Fonla
My Positions	Мои позиции	Mis posiciones	我的仓位	내 포지션	Pozisyonlarım
Position redeemed	Позиция погашена	Posición canjeada	仓位已赎回	포지션 상환 완료	Pozisyon bozduruldu
Search Polymarket…	Поиск Polymarket…	Buscar en Polymarket…	搜索 Polymarket…	Polymarket 검색…	Polymarket'te ara…
Searching…	Поиск…	Buscando…	搜索中…	검색 중…	Aranıyor…
No matching markets	Нет подходящих рынков	Sin mercados coincidentes	无匹配市场	일치하는 마켓 없음	Eşleşen piyasa yok
Sync Journal	Синхр. журнал	Sincronizar diario	同步交易日志	저널 동기화	Günlüğü Eşitle
Journal synced	Журнал синхронизирован	Diario sincronizado	日志已同步	저널 동기화됨	Günlük eşitlendi
Redeemable	К выводу	Canjeable	可赎回	상환 가능	Bozdurulabilir
Polymarket Positions	Позиции Polymarket	Posiciones Polymarket	Polymarket 仓位	Polymarket 포지션	Polymarket Pozisyonları
Wallet mode saved	Режим кошелька сохранён	Modo de billetera guardado	钱包模式已保存	지갑 모드 저장됨	Cüzdan modu kaydedildi
Related Polymarket	Связанные рынки Polymarket	Polymarket relacionado	相关 Polymarket 市场	관련 Polymarket 마켓	İlgili Polymarket
Telegram Public Channels	Публичные каналы Telegram	Canales públicos de Telegram	Telegram 公开频道	Telegram 공개 채널	Herkese Açık Telegram Kanalları
Channel handle	Имя канала	Handle del canal	频道名称	채널 핸들	Kanal adı
Add channel	Добавить канал	Añadir canal	添加频道	채널 추가	Kanal ekle
Channel added	Канал добавлен	Canal añadido	频道已添加	채널 추가됨	Kanal eklendi
Failed to save channel	Не удалось сохранить канал	No se pudo guardar el canal	保存频道失败	채널 저장 실패	Kanal kaydedilemedi
Failed to remove channel	Не удалось удалить канал	No se pudo eliminar el canal	删除频道失败	채널 삭제 실패	Kanal kaldırılamadı
Connector Diagnostics	Диагностика коннекторов	Diagnóstico de conectores	连接器诊断	커넥터 진단	Bağlayıcı Tanılama
Testing…	Проверка…	Probando…	测试中…	테스트 중…	Test ediliyor…
OK	ОК	OK	正常	정상	Tamam
Situation Map	Карта обстановки	Mapa de situación	态势地图	상황 지도	Durum Haritası
Global Situation Map	Глобальная карта обстановки	Mapa global de situación	全球态势地图	글로벌 상황 지도	Küresel Durum Haritası
Chokepoints	Узкие проливы	Puntos clave	关键咽喉	전략 요충지	Boğazlar
Reset view	Сбросить вид	Restablecer vista	重置视图	보기 초기화	Görünümü sıfırla
Geo signals	Геосигналы	Señales geo	地理信号	지리 신호	Coğrafi sinyaller
Chokepoints elevated	Проливы повыш.	Puntos en alerta	咽喉警戒	요충지 경계	Yüksek riskli boğaz
Tactical Dossier	Тактическое досье	Dossier táctico	战术简报	전술 도시에	Taktik Dosya
Maritime Chokepoint	Морской пролив	Paso marítimo clave	海上咽喉要道	해상 전략 요충지	Deniz Geçiş Noktası
Nearby signals	Ближайшие сигналы	Señales cercanas	附近信号	인근 신호	Yakındaki sinyaller
No active alerts near this chokepoint.	Нет активных тревог рядом с этим проливом.	No hay alertas activas cerca de este punto clave.	该咽喉要道附近暂无活跃警报。	이 요충지 인근에 활성 경보가 없습니다.	Bu geçiş noktası yakınında aktif uyarı yok.
Crisis Cluster	Кризисный кластер	Clúster de crisis	危机聚类	위기 클러스터	Kriz Kümesi
signals	сигналов	señales	条信号	건 신호	sinyal
Open in Wire	Открыть в ленте	Abrir en cable	在快讯中打开	와이어에서 열기	Akışta aç
Global Flashpoints	Горячие точки	Focos globales	全球热点	글로벌 분쟁 지점	Küresel Odak Noktaları
Strategic Chokepoints	Стратегические проливы	Puntos estratégicos	战略咽喉要道	전략적 해상 요충지	Stratejik Boğazlar
Active Clusters	Активные кластеры	Clústeres activos	活跃聚类	활성 클러스터	Aktif Kümeler
Failed to enable starter desk	Не удалось включить стартовый набор	Error al activar escritorio inicial	启用初始资讯台失败	스타터 데스크 활성화 실패	Başlangıç masası etkinleştirilemedi
Enable Starter Desk (Macro + Crypto + Telegram)	Включить старт-набор (Макро + Крипто + Telegram)	Activar Desk inicial (Macro + Cripto + Telegram)	一键启用初始台（宏观 + 加密 + Telegram）	스타터 데스크 켜기 (매크로 + 크립토 + Telegram)	Başlangıç Masasını Aç (Makro + Kripto + Telegram)
Failed to update source	Не удалось обновить источник	Error al actualizar fuente	更新数据源失败	소스 업데이트 실패	Kaynak güncellenemedi
Pinned curated X accounts	Закреплены проверенные X-аккаунты	Cuentas X seleccionadas fijadas	已固定精选 X 账号	선별된 X 계정 고정됨	Seçili X hesapları sabitlendi
Failed to load X catalog	Не удалось загрузить каталог X	Error al cargar catálogo X	加载 X 目录失败	X 카탈로그 불러오기 실패	X kataloğu yüklenemedi
Pin 65 X accounts	Закрепить 65 X-аккаунтов	Fijar 65 cuentas X	固定 65 个 X 账号	65개 X 계정 고정	65 X hesabını sabitle
Feed Catalog	Каталог лент	Catálogo de feeds	数据源目录	피드 카탈로그	Akış Kataloğu
Filter sources	Фильтр источников	Filtrar fuentes	筛选数据源	소스 필터링	Kaynakları filtrele
Search feeds, tickers, Telegram…	Поиск лент, тикеров, Telegram…	Buscar feeds, tickers, Telegram…	搜索源、代码、Telegram…	피드, 티커, Telegram 검색…	Akış, sembol, Telegram ara…
Pack	Пакет	Paquete	包	팩	Paket
Mute	Откл.	Silenciar	静音	음소거	Sustur
Graph	Граф	Grafo	图谱	그래프	Grafik
Impact Graph	Граф влияния	Grafo de impacto	影响图谱	영향 그래프	Etki Grafiği
Breaking	Срочно	Última hora	快讯	속보	Son Dakika
Audio Squawk	Аудио-сигнал	Alerta sonora	语音播报提示	오디오 스쿼크	Sesli Uyarı
Squawk on	Сигнал вкл.	Sonido activo	提示音已开	스쿼크 켜짐	Sesli uyarı açık
Squawk muted	Сигнал выкл.	Sonido silenciado	提示音已静音	스쿼크 음소거	Sesli uyarı sessiz
Live Streams	Прямые эфиры	Transmisiones en vivo	实时直播	라이브 스트림	Canlı Yayınlar
Open official stream	Открыть официальный эфир	Abrir transmisión oficial	打开官方直播	공식 스트림 열기	Resmi yayını aç
Load embedded player	Загрузить плеер	Cargar reproductor	加载内嵌播放器	내장 플레이어 불러오기	Gömülü oynatıcıyı yükle
Hide embedded player	Скрыть плеер	Ocultar reproductor	隐藏播放器	플레이어 숨기기	Oynatıcıyı gizle
Zero background connections until opened	Нет фоновых подключений до открытия	Sin conexiones en segundo plano hasta abrir	打开前零后台连接	열기 전까지 백그라운드 연결 없음	Açılana kadar arka plan bağlantısı kurulmaz
Build DAG	Собрать DAG	Crear DAG	构建 DAG	DAG 생성	DAG Oluştur
Automate DAG	Автоматизация DAG	Automatizar DAG	自动化 DAG	DAG 자동화	DAG Otomasyonu
since headline	с момента новости	desde el titular	自消息发布起	속보 이후	haberden beri
Open Chart	Открыть график	Abrir gráfico	打开图表	차트 열기	Grafiği Aç
Fast-lane news	Быстрая лента новостей	Noticias rápidas	极速快讯	고속 뉴스	Hızlı hat haberleri
Prediction odds shift	Сдвиг шансов прогноза	Cambio en cuotas	预测赔率异动	예측 확률 변동	Tahmin oranı değişimi
Visual DAG attached	Визуальный DAG прикреплён	DAG visual adjunto	已附加可视化 DAG	시각 DAG 첨부됨	Görsel DAG eklendi
Corroborating wires	Подтверждающие ленты	Agencias corroborantes	多源交叉验证	교차 확인 와이어	Doğrulayan ajanslar
Macro / Geo Lead-Lag (HL + Polymarket)	Макро / Гео Lead-Lag (HL + Polymarket)	Macro / Geo Lead-Lag (HL + Polymarket)	宏观/地缘领先滞后 (HL + Polymarket)	매크로 / 지정학 선행-후행 (HL + Polymarket)	Makro / Jeo Öncü-Artçı (HL + Polymarket)
Exploit / Depeg Circuit Breaker	Предохранитель Exploit / Depeg	Cortacircuitos Exploit / Depeg	漏洞/脱锚熔断器	익스플로잇 / 디페그 서킷 브레이커	Exploit / Depeg Devre Kesici
Polymarket Rule-Audited Spread Guard	Аудит правил спреда Polymarket	Guardia de spread auditada Polymarket	Polymarket 规则审计价差守护	Polymarket 규칙 감사 스프레드 가드	Polymarket Kural Denetimli Makas Koruması
Macro Blackout Regime Sizer	Сайзер режима макро-блэкаута	Ajuste de tamaño en bloqueo macro	宏观静默期仓位控制器	매크로 블랙아웃 레짐 사이저	Makro Kara Liste Pozisyon Ölçekleyici
Global Feed Directory	Глобальный каталог лент	Directorio global de feeds	全球数据源目录	글로벌 피드 디렉터리	Küresel Akış Dizini
Topic	Тема	Tema	主题	주제	Konu
Direct RSS	Прямой RSS	RSS directo	直连 RSS	직접 RSS	Doğrudan RSS
Google News	Google Новости	Google News	Google 新闻	구글 뉴스	Google Haberler
Enabled only	Только активные	Solo activos	仅已启用	활성 항목만	Yalnızca etkinler
Enable visible	Включить показанные	Activar visibles	启用当前显示	표시 항목 활성화	Görünenleri etkinleştir
Load more feeds	Загрузить ещё ленты	Cargar más feeds	加载更多数据源	피드 더 불러오기	Daha fazla akış yükle
No matching feeds	Нет подходящих лент	Sin feeds coincidentes	无匹配数据源	일치하는 피드 없음	Eşleşen akış yok
Resolving live stream…	Поиск прямого эфира…	Buscando transmisión en vivo…	正在解析直播流…	라이브 스트림 확인 중…	Canlı yayın çözümleniyor…
Stream offline or embed disabled	Эфир офлайн или встраивание отключено	Transmisión fuera de línea o inserción desactivada	直播已离线或禁用嵌入	스트림이 오프라인이거나 임베드가 비활성화되었습니다	Yayın çevrimdışı veya gömme devre dışı
All languages	Все языки	Todos los idiomas	所有语言	모든 언어	Tüm diller
All topics	Все темы	Todos los temas	所有主题	모든 주제	Tüm konular
Wire	Лента	Cable	快讯	와이어	Akış
Command Terminal	Командный терминал	Terminal de comando	指挥终端	커맨드 터미널	Komuta Terminali
Desk Lens	Фокус стола	Filtro de mesa	桌面视角	데스크 렌즈	Masa Odağı
Equities & AI	Акции и ИИ	Acciones e IA	股票与 AI	주식 및 AI	Hisseler ve YZ
Geo	Гео	Geo	地缘	지정학	Jeopolitik
Customize panels	Настроить панели	Personalizar paneles	自定义面板	패널 맞춤 설정	Panelleri özelleştir
Tradable Watchlist	Торговый список	Lista operable	可交易自选	거래 가능 관심종목	İşlem İzleme Listesi
Live Predictions	Рынки прогнозов	Predicciones en vivo	实时预测市场	실시간 예측 시장	Canlı Tahminler
Macro Calendar	Макро-календарь	Calendario macro	宏观日历	매크로 캘린더	Makro Takvim
4D Pulse & Risk	4D-пульс и риск	Pulso 4D y riesgo	4D 脉搏与风险	4D 펄스 및 리스크	4D Nabız ve Risk
Screener & Seasonality	Скринер и сезонность	Escáner y estacionalidad	筛选器与季节性	스크리너 및 계절성	Tarayıcı ve Mevsimsellik
News Workflows	Новостные сценарии	Flujos de noticias	新闻工作流	뉴스 워크플로	Haber İş Akışları
AI Desk Brief	ИИ-сводка стола	Resumen IA de mesa	AI 交易桌简报	AI 데스크 브리핑	YZ Masa Özeti
Click a channel to stream live	Выберите канал для эфира	Pulsa un canal para ver en vivo	点击频道开始直播	채널을 클릭해 실시간 시청	Canlı izlemek için kanal seçin
Deduplicated	Без дублей	Sin duplicados	已去重	중복 제거됨	Tekilleştirilmiş
sources	источн.	fuentes	来源	출처	kaynak
Macro Blackout	Макро-блэкаут	Bloqueo macro	宏观静默期	매크로 블랙아웃	Makro Kara Liste
Run Now	Запустить	Ejecutar ahora	立即运行	지금 실행	Şimdi Çalıştır
View Tasks	К задачам	Ver tareas	查看任务	작업 보기	Görevleri Gör
No upcoming macro events	Нет ближайших макро-событий	Sin eventos macro próximos	暂无即将发布的宏观事件	예정된 매크로 이벤트 없음	Yaklaşan makro etkinlik yok
No news workflows yet	Новостных сценариев пока нет	Aún no hay flujos de noticias	暂无新闻工作流	아직 뉴스 워크플로가 없습니다	Henüz haber iş akışı yok
Reset panels	Сбросить панели	Restablecer paneles	重置面板	패널 초기화	Panelleri sıfırla
Quick Trade	Быстрый ордер	Operación rápida	快速交易	빠른 거래	Hızlı İşlem
Command	Командный	Comando	指挥布局	커맨드	Komuta
Story Card	Карточка новости	Tarjeta de noticia	快讯详情卡	스토리 카드	Haber Kartı
Order size (USD)	Объём ордера (USD)	Tamaño de orden (USD)	下单金额 (USD)	주문 금액 (USD)	Emir tutarı (USD)
Est. quantity	Расч. кол-во	Cant. est.	预计数量	예상 수량	Tahm. miktar
Limit price	Лимитная цена	Precio límite	限价	지정가	Limit fiyatı
Open Full Chart	Открыть график	Abrir gráfico completo	打开完整图表	전체 차트 열기	Tam Grafiği Aç
Order submitted	Ордер отправлен	Orden enviada	订单已提交	주문 제출됨	Emir gönderildi
Paper execution	Демо-исполнение	Ejecución simulada	模拟执行	모의 체결	Simülasyon işlemi
Stop loss (optional)	Стоп-лосс (опц.)	Stop loss (opcional)	止损（可选）	손절가(선택)	Zarar durdur (isteğe bağlı)
Take profit (optional)	Тейк-профит (опц.)	Take profit (opcional)	止盈（可选）	익절가(선택)	Kâr al (isteğe bağlı)
News catalyst	Новостной драйвер	Catalizador de noticias	新闻催化	뉴스 촉매	Haber katalizörü
Enter a valid USD size	Введите корректную сумму в USD	Ingresa un monto válido en USD	请输入有效的 USD 金额	유효한 USD 금액을 입력하세요	Geçerli bir USD tutarı girin
Restore from backup	Восстановить из резервной копии	Restaurar desde copia de seguridad	从备份恢复	백업에서 복원	Yedekten geri yükle
Zero-secrets export failed.	Не удалось выполнить экспорт без секретов.	Error al exportar sin secretos.	无密钥导出失败。	비밀 제외 내보내기에 실패했습니다.	Sırsız dışa aktarma başarısız oldu.
Vault private keys excluded	Закрытые ключи хранилища исключены	Claves privadas de la bóveda excluidas	已排除金库私钥	금고 개인 키 제외됨	Kasa özel anahtarları hariç tutuldu
Wallet inventory unavailable	Список кошельков недоступен	Lista de billeteras no disponible	钱包列表不可用	지갑 목록을 불러올 수 없습니다	Cüzdan listesine ulaşılamıyor
Check the backup timestamp	Проверьте время резервного копирования	Comprueba la fecha y hora de la copia	请检查备份时间	백업 시간을 확인하세요	Yedekleme zamanını kontrol edin
Wallets not backed up	Кошельки не скопированы	Billeteras sin copia de seguridad	钱包未备份	지갑이 백업되지 않았습니다	Cüzdanlar yedeklenmedi
Never backed up	Резервная копия не создавалась	Sin copia de seguridad	从未备份	백업 기록 없음	Hiç yedeklenmedi
new wallets since backup	новых кошельков после бэкапа	billeteras nuevas desde la copia	个备份后新增钱包	개 백업 이후 새 지갑	yedekten sonra yeni cüzdan
Last backup	Последний бэкап	Última copia	上次备份	마지막 백업	Son yedek
Backup & restore	Резервное копирование и восстановление	Copia de seguridad y restauración	备份与恢复	백업 및 복원	Yedekleme ve geri yükleme
Restore backup	Восстановить копию	Restaurar copia	恢复备份	백업 복원	Yedeği geri yükle
Zero-secrets export	Экспорт без секретов	Exportar sin secretos	无密钥导出	비밀 제외 내보내기	Sırsız dışa aktarma
Support bundle	Пакет диагностики	Paquete de soporte	诊断支持包	지원 진단 번들	Destek paketi
Could not generate key.	Не удалось создать ключ.	No se pudo generar la clave.	无法生成密钥。	키를 생성할 수 없습니다.	Anahtar oluşturulamadı.
Copy failed.	Не удалось скопировать.	Error al copiar.	复制失败。	복사에 실패했습니다.	Kopyalama başarısız oldu.
Passphrase must be at least 12 characters.	Парольная фраза должна содержать не менее 12 символов.	La frase de contraseña debe tener al menos 12 caracteres.	密码短语至少需要 12 个字符。	암호 문구는 최소 12자 이상이어야 합니다.	Parola ifadesi en az 12 karakter olmalıdır.
Passphrases do not match.	Парольные фразы не совпадают.	Las frases de contraseña no coinciden.	两次输入的密码短语不一致。	암호 문구가 일치하지 않습니다.	Parola ifadeleri eşleşmiyor.
Confirm you saved the recovery key offline.	Подтвердите, что сохранили ключ восстановления офлайн.	Confirma que guardaste la clave de recuperación sin conexión.	请确认您已离线保存恢复密钥。	복구 키를 오프라인에 저장했음을 확인하세요.	Kurtarma anahtarını çevrimdışı kaydettiğinizi onaylayın.
Encrypted full backup	Полная зашифрованная копия	Copia completa cifrada	完整加密备份	암호화 전체 백업	Şifreli tam yedek
Encrypted app backup	Зашифрованная копия приложения	Copia cifrada de la aplicación	加密应用备份	암호화 앱 백업	Şifreli uygulama yedeği
Select a .fasedbackup file.	Выберите файл .fasedbackup.	Selecciona un archivo .fasedbackup.	请选择一个 .fasedbackup 文件。	.fasedbackup 파일을 선택하세요.	Bir .fasedbackup dosyası seçin.
Enter backup passphrase or 24-word recovery key.	Введите парольную фразу или 24-словный ключ восстановления.	Ingresa la frase de contraseña o la clave de recuperación de 24 palabras.	请输入备份密码短语或 24 词恢复密钥。	백업 암호 문구 또는 24단어 복구 키를 입력하세요.	Yedek parolasını veya 24 kelimelik kurtarma anahtarını girin.
No signal	Нет сигнала	Sin señal	无信号	신호 없음	Sinyal yok
Exit long	Закрытие лонга	Cerrar posición larga	平多	롱 청산	Uzun pozisyondan çık
Exit short	Закрытие шорта	Cerrar posición corta	平空	숏 청산	Kısa pozisyondan çık
Signal preview unavailable	Предпросмотр сигнала недоступен	Vista previa de señal no disponible	信号预览不可用	신호 미리보기를 사용할 수 없습니다	Sinyal önizlemesi kullanılamıyor
Preview signal	Посмотреть сигнал	Ver señal	预览信号	신호 미리보기	Sinyali önizle
Signal only. Orders, notifications and reflection are skipped. This does not approve a Paper run.	Только сигнал. Без ордеров, уведомлений и анализа. Запуск в Paper не одобрен.	Solo señal. Se omiten órdenes, notificaciones y reflexión. No se autoriza una ejecución en Paper.	仅预览信号。跳过订单、通知和复盘，不授权模拟运行。	신호만 표시합니다. 주문, 알림, 회고를 건너뛰며 모의 실행을 승인하지 않습니다.	Yalnızca sinyal. Emirler, bildirimler ve değerlendirme atlanır. Bu işlem Paper çalıştırmasına onay vermez.
Install the matching Hub script and open the chart first.	Сначала установите соответствующий скрипт Hub и откройте график.	Primero instala el script correspondiente de Hub y abre el gráfico.	请先安装对应的 Hub 脚本并打开图表。	먼저 해당 Hub 스크립트를 설치하고 차트를 여세요.	Önce ilgili Hub betiğini yükleyin ve grafiği açın.
Wait for pending work to finish.	Дождитесь завершения текущих задач.	Espera a que finalicen las tareas pendientes.	请等待待处理的任务完成。	진행 중인 작업이 끝날 때까지 기다리세요.	Bekleyen işlerin tamamlanmasını bekleyin.
Check outstanding orders and charges before restarting.	Перед перезапуском проверьте открытые ордера и списания.	Revisa las órdenes y los cargos pendientes antes de reiniciar.	重启前请检查未完成的订单和待处理费用。	다시 시작하기 전에 미결 주문과 청구 내역을 확인하세요.	Yeniden başlatmadan önce açık emirleri ve bekleyen ücretleri kontrol edin.
Task worker	Обработчик задач	Procesador de tareas	任务处理器	작업 처리기	Görev işleyicisi
Idle	Ожидание	Inactivo	空闲	대기 중	Boşta
Background work needs attention. Check the worker status before restarting.	Проверьте состояние фоновых задач перед перезапуском.	Revisa el estado de las tareas en segundo plano antes de reiniciar.	后台任务需要关注。重启前请检查工作进程状态。	백그라운드 작업에 문제가 있습니다. 다시 시작하기 전에 상태를 확인하세요.	Yeniden başlatmadan önce arka plan görevlerinin durumunu kontrol edin.
Last success	Последняя успешная проверка	Última comprobación correcta	上次成功	마지막 성공	Son başarılı denetim
Last failure	Последняя ошибка	Último fallo	上次失败	마지막 실패	Son hata
Next check	Следующая проверка	Próxima comprobación	下次检查	다음 확인	Sonraki denetim
Stalled	Нет прогресса	Sin avance	任务停滞	지연됨	Takıldı
Review tool changes	Проверить изменения инструмента	Revisar cambios de la herramienta	查看工具更改	도구 변경 사항 검토	Araç değişikliklerini incele
Calls blocked until approval	До одобрения вызовы заблокированы	Llamadas bloqueadas hasta la aprobación	批准前无法调用	승인 전까지 호출 차단	Onaya kadar çağrılar engellendi
Previous SHA-256	Предыдущий SHA-256	SHA-256 anterior	之前的 SHA-256	이전 SHA-256	Önceki SHA-256
Pending SHA-256	SHA-256 на проверке	SHA-256 pendiente	待批准的 SHA-256	승인 대기 중인 SHA-256	Onay bekleyen SHA-256
No previous definition	Нет предыдущего определения	Sin definición anterior	无先前定义	이전 정의 없음	Önceki tanım yok
Approve tool definition	Одобрить определение инструмента	Aprobar definición de herramienta	批准工具定义	도구 정의 승인	Araç tanımını onayla
Sync again to review the latest definition.	Синхронизируйте снова, чтобы проверить актуальное определение.	Vuelve a sincronizar para revisar la última definición.	请重新同步以查看最新定义。	다시 동기화하여 최신 정의를 검토하세요.	Son tanımı incelemek için yeniden eşitleyin.
Finishing work	Завершение работы	Finalizando tareas	正在等待任务结束	작업 마무리 중	Görevler tamamlanıyor
Some keys excluded	Часть ключей исключена	Algunas claves excluidas	部分密钥已排除	일부 키 제외	Bazı anahtarlar hariç tutuldu
Vault private key records were excluded. Keep separate recovery material for wallets outside the retained HD root.	Записи закрытых ключей хранилища исключены. Сохраните отдельные данные восстановления для кошельков, не связанных с сохранённым корневым HD-ключом.	Se excluyeron los registros de claves privadas de la bóveda. Guarde por separado los datos de recuperación de las billeteras que no derivan de la raíz HD conservada.	已排除金库私钥记录。请单独保存无法从保留的 HD 根密钥派生的钱包的恢复资料。	금고 개인 키 기록이 제외되었습니다. 보관된 HD 루트에서 파생되지 않은 지갑의 복구 자료는 별도로 보관하세요.	Kasa özel anahtar kayıtları hariç tutuldu. Saklanan HD kökünden türetilmeyen cüzdanlar için kurtarma bilgilerini ayrı tutun.
Vault key records are incomplete. Keep the original backup and check your offline recovery material.	Записи ключей хранилища неполны. Сохраните исходную резервную копию и проверьте данные для автономного восстановления.	Faltan datos de las claves de la bóveda. Conserve la copia original y compruebe los datos de recuperación sin conexión.	金库密钥记录不完整。请保留原始备份并检查离线恢复资料。	보관소 키 기록이 불완전합니다. 원본 백업을 보관하고 오프라인 복구 자료를 확인하세요.	Kasa anahtar kayıtları eksik. Orijinal yedeği saklayın ve çevrimdışı kurtarma bilgilerinizi kontrol edin.
An HD root can recreate vault keys. Keep the original backup. A filtered export is unavailable.	Корневой HD-ключ позволяет восстановить ключи хранилища. Сохраните исходную копию. Экспорт с исключением ключей недоступен.	La raíz HD puede regenerar las claves de la bóveda. Conserve la copia original. La exportación filtrada no está disponible.	HD 根密钥可重新生成金库密钥。请保留原始备份。无法导出筛选后的备份。	HD 루트로 보관소 키를 복원할 수 있습니다. 원본 백업을 보관하세요. 필터링된 내보내기는 사용할 수 없습니다.	HD kökü kasa anahtarlarını yeniden oluşturabilir. Orijinal yedeği saklayın. Filtreli dışa aktarma kullanılamıyor.
Keep this archive. Until the missing keys are recovered, you cannot create another wallet backup.	Сохраните этот архив. Пока отсутствующие ключи не восстановлены, создать новую резервную копию кошельков нельзя.	Conserve este archivo. Hasta que recupere las claves que faltan, no podrá crear otra copia de las billeteras.	请保留此存档。恢复缺失的密钥之前，无法再次备份钱包。	이 파일을 보관하세요. 누락된 키를 복구할 때까지 지갑 백업을 새로 만들 수 없습니다.	Bu arşivi saklayın. Eksik anahtarlar kurtarılana kadar yeni bir cüzdan yedeği oluşturamazsınız.
Keep the old executor offline. Restored automation stays paused. Check open orders and pending work before reactivating automation.	Не запускайте прежний исполнитель. Восстановленная автоматизация приостановлена. Перед возобновлением проверьте открытые ордера и незавершённые задачи.	Mantenga desconectado el ejecutor anterior. La automatización restaurada permanece en pausa. Revise las órdenes abiertas y las tareas pendientes antes de reactivarla.	请让旧执行器保持离线。恢复的自动化任务将保持暂停。重新启用前，请检查未成交订单和待处理任务。	이전 실행기를 오프라인으로 유지하세요. 복원된 자동화는 일시 중지 상태입니다. 다시 활성화하기 전에 미체결 주문과 대기 중인 작업을 확인하세요.	Önceki yürütücüyü çevrimdışı tutun. Geri yüklenen otomasyon duraklatılmış durumda kalır. Yeniden etkinleştirmeden önce açık emirleri ve bekleyen işleri kontrol edin.
The restored signer is frozen and live mainnet trading is disabled.	Восстановленный модуль подписи заморожен. Реальная торговля в основной сети отключена.	El firmante restaurado está bloqueado y las operaciones reales en la red principal están desactivadas.	恢复的签名器已冻结，主网实盘交易已禁用。	복원된 서명기는 동결되었으며 메인넷 실거래는 비활성화되어 있습니다.	Geri yüklenen imzalayıcı donduruldu ve ana ağda gerçek işlemler devre dışı bırakıldı.
This backup retains an HD root that can recreate vault keys. Treat it as a full secret backup.	В копии сохранён корневой ключ HD, позволяющий восстановить ключи хранилища. Защищайте её как полную копию с секретами.	Esta copia contiene una raíz HD que permite recuperar las claves de la bóveda. Protégela como una copia completa con secretos.	此备份保留了可重新生成金库密钥的 HD 根密钥。请按包含全部机密的备份进行保护。	이 백업에는 금고 키를 다시 생성할 수 있는 HD 루트가 있습니다. 모든 비밀 정보가 담긴 백업처럼 보호하세요.	Bu yedek, kasa anahtarlarını yeniden oluşturabilen bir HD kökü içeriyor. Tüm gizli bilgileri içeren bir yedek gibi koruyun.
Vault private keys	Приватные ключи хранилища	Claves privadas de la bóveda	保险库私钥	금고 개인 키	Kasa özel anahtarları
Excluded	Исключены	Excluidas	已排除	제외됨	Hariç tutuldu
Not excluded	Не исключены	No excluidas	未排除	제외되지 않음	Hariç tutulmadı
HD roots	Корневые ключи HD	Claves raíz HD	HD 根密钥	HD 루트 키	HD kök anahtarları
Server settings stay on this device. The source settings remain in the backup.	На этом устройстве сохранятся его настройки сервера. Исходные настройки останутся в резервной копии.	Se conservarán los ajustes del servidor de este dispositivo. Los ajustes de origen permanecerán en la copia de seguridad.	将保留此设备的服务器设置。源设备的设置仍保存在备份中。	이 기기의 서버 설정이 유지됩니다. 원본 설정은 백업에 남습니다.	Bu cihazın sunucu ayarları korunur. Kaynak ayarlar yedekte kalır.
Compare this SHA-256 with a trusted copy before restoring.	Перед восстановлением сравните SHA-256 с доверенной копией.	Compara este SHA-256 con una copia de confianza antes de restaurar.	恢复前，请将此 SHA-256 与可信副本进行比较。	복원하기 전에 이 SHA-256을 신뢰할 수 있는 사본과 비교하세요.	Geri yüklemeden önce bu SHA-256 değerini güvenilir bir kopyayla karşılaştırın.
Backup changed. Verify this backup again.	Резервная копия изменилась. Проверьте её снова.	La copia de seguridad cambió. Vuelve a verificarla.	备份已更改，请重新验证。	백업이 변경되었습니다. 다시 확인하세요.	Yedek değişti. Yeniden doğrulayın.
Verify this backup again.	Проверьте эту резервную копию снова.	Vuelve a verificar esta copia de seguridad.	请重新验证此备份。	이 백업을 다시 확인하세요.	Bu yedeği yeniden doğrulayın.
Restore outcome unknown. Check the destination before trying again.	Результат восстановления неизвестен. Проверьте целевую систему перед повторной попыткой.	Se desconoce el resultado de la restauración. Comprueba el destino antes de volver a intentarlo.	恢复结果未知。重试前请检查目标位置。	복원 결과를 알 수 없습니다. 다시 시도하기 전에 대상을 확인하세요.	Geri yükleme sonucu bilinmiyor. Tekrar denemeden önce hedefi kontrol edin.
Invalid backup file size.	Недопустимый размер файла резервной копии.	Tamaño de archivo de copia de seguridad no válido.	备份文件大小无效。	백업 파일 크기가 올바르지 않습니다.	Yedek dosyasının boyutu geçersiz.
Backup request is too large. Use a shorter passphrase.	Запрос на резервное копирование слишком большой. Используйте более короткую парольную фразу.	La solicitud de copia de seguridad es demasiado grande. Usa una frase de contraseña más corta.	备份请求过大。请使用较短的密码。	백업 요청이 너무 큽니다. 더 짧은 암호를 사용하세요.	Yedekleme isteği çok büyük. Daha kısa bir parola kullanın.
Invalid backup passphrase.	Неверная парольная фраза резервной копии.	Frase de contraseña de la copia de seguridad no válida.	备份密码无效。	백업 암호가 올바르지 않습니다.	Yedek parolası geçersiz.
Backup verification failed.	Проверка резервной копии не пройдена.	Error al verificar la copia de seguridad.	备份验证失败。	백업 검증에 실패했습니다.	Yedek doğrulaması başarısız oldu.
Backup restored.	Резервная копия восстановлена.	Copia de seguridad restaurada.	备份已恢复。	백업이 복원되었습니다.	Yedek geri yüklendi.
Backup restore failed.	Не удалось восстановить резервную копию.	Error al restaurar la copia de seguridad.	备份恢复失败。	백업 복원에 실패했습니다.	Yedek geri yükleme başarısız oldu.
24-word recovery key	Ключ восстановления из 24 слов	Clave de recuperación de 24 palabras	24 词恢复密钥	24단어 복구 키	24 kelimelik kurtarma anahtarı
Print	Печать	Imprimir	打印	인쇄	Yazdır
Use passphrase	Использовать парольную фразу	Usar frase de contraseña	使用密码短语	암호 문구 사용	Parola kullan
I saved this recovery key offline	Я сохранил этот ключ восстановления офлайн	Guardé esta clave de recuperación sin conexión	我已离线保存此恢复密钥	이 복구 키를 오프라인에 저장했습니다	Bu kurtarma anahtarını çevrimdışı kaydettim
Generate 24-word key	Создать 24-словный ключ	Generar clave de 24 palabras	生成 24 词密钥	24단어 키 생성	24 kelimelik anahtar oluştur
Confirm passphrase	Подтвердите парольную фразу	Confirmar frase de contraseña	确认密码短语	암호 문구 확인	Parolayı onayla
Include custody wallets & keys	Включить кошельки и ключи custody	Incluir billeteras y claves de custodia	包含托管钱包和密钥	수탁 지갑 및 키 포함	Saklama cüzdanlarını ve anahtarlarını dahil et
Exclude cold Vault private keys	Исключить приватные ключи холодного Vault	Excluir claves privadas del Vault frío	排除冷 Vault 私钥	콜드 Vault 개인 키 제외	Soğuk Vault özel anahtarlarını hariç tut
Include candle history	Включить историю свечей	Incluir historial de velas	包含 K 线历史数据	캔들 기록 포함	Mum geçmişini dahil et
Encrypting…	Шифрование…	Cifrando…	正在加密…	암호화 중…	Şifreleniyor…
Backup file	Файл копии	Archivo de copia	备份文件	백업 파일	Yedek dosyası
Passphrase or 24-word recovery key	Парольная фраза или ключ из 24 слов	Frase de contraseña o clave de 24 palabras	密码短语或 24 词恢复密钥	암호 문구 또는 24단어 복구 키	Parola veya 24 kelimelik kurtarma anahtarı
Verifying…	Проверка…	Verificando…	正在验证…	검증 중…	Doğrulanıyor…
Verify backup	Проверить копию	Verificar copia	验证备份	백업 검증	Yedeği doğrula
Verified backup	Копия проверена	Copia verificada	备份已验证	검증된 백업	Doğrulanmış yedek
App keys	Ключи приложения	Claves de la app	应用密钥	앱 키	Uygulama anahtarları
Files	Файлы	Archivos	文件	파일	Dosyalar
Solana wallets	Кошельки Solana	Billeteras Solana	Solana 钱包	Solana 지갑	Solana cüzdanları
EVM wallets	Кошельки EVM	Billeteras EVM	EVM 钱包	EVM 지갑	EVM cüzdanları
Lighter keys	Ключи Lighter	Claves de Lighter	Lighter 密钥	Lighter 키	Lighter anahtarları
Vault wallets	Кошельки хранилища	Billeteras de la bóveda	金库钱包	금고 지갑	Kasa cüzdanları
Hyperliquid keys	Ключи Hyperliquid	Claves Hyperliquid	Hyperliquid 密钥	Hyperliquid 키	Hyperliquid anahtarları
Change file	Выбрать другой файл	Cambiar archivo	更换文件	파일 변경	Dosyayı değiştir
Restoring…	Восстановление…	Restaurando…	正在恢复…	복원 중…	Geri yükleniyor…
Restore & re-seal keys	Восстановить и перешифровать ключи	Restaurar y resellar claves	恢复并重新封装密钥	복원 및 키 재봉인	Geri yükle ve anahtarları yeniden mühürle
Connect API Wallet	Подключить API-кошелёк	Conectar billetera API	连接 API 钱包	API 지갑 연결	API Cüzdanı Bağla
Connect Lighter API Wallet	Подключить API-кошелёк Lighter	Conectar billetera API de Lighter	连接 Lighter API 钱包	Lighter API 지갑 연결	Lighter API Cüzdanı Bağla
No API wallets yet	Пока нет API-кошельков	Aún no hay billeteras API	暂无 API 钱包	아직 API 지갑이 없습니다	Henüz API cüzdanı yok
All API Wallets	Все API-кошельки	Todas las billeteras API	所有 API 钱包	모든 API 지갑	Tüm API Cüzdanları
Lighter API	Lighter API	Lighter API	Lighter API	Lighter API	Lighter API
Testnet (300)	Тестнет (300)	Testnet (300)	测试网 (300)	테스트넷 (300)	Testnet (300)
Mainnet (304)	Мейннет (304)	Mainnet (304)	主网 (304)	메인넷 (304)	Mainnet (304)
L2 Key Mode	Режим L2-ключа	Modo de clave L2	L2 密钥模式	L2 키 모드	L2 Anahtar Modu
Looking up…	Поиск…	Buscando…	查询中…	조회 중…	Sorgulanıyor…
Account index	Индекс аккаунта	Índice de cuenta	账户索引	계정 인덱스	Hesap indeksi
API key index	Индекс API-ключа	Índice de clave API	API 密钥索引	API 키 인덱스	API anahtar indeksi
L2 private key (40-byte hex, encrypted)	Приватный L2-ключ (40 байт hex, шифруется)	Clave privada L2 (hex de 40 bytes, cifrada)	L2 私钥（40 字节十六进制，加密保存）	L2 개인키 (40바이트 hex, 암호화됨)	L2 özel anahtarı (40 bayt hex, şifreli)
Enter Main 0x address first	Сначала введите основной 0x-адрес	Introduce primero la dirección 0x principal	请先输入主 0x 地址	먼저 메인 0x 주소를 입력하세요	Önce ana 0x adresini girin
No Lighter account found for this address	Аккаунт Lighter для этого адреса не найден	No se encontró cuenta de Lighter para esta dirección	未找到此地址对应的 Lighter 账户	이 주소에 대한 Lighter 계정을 찾을 수 없습니다	Bu adres için Lighter hesabı bulunamadı
Lighter lookup failed	Ошибка поиска в Lighter	Error al buscar en Lighter	Lighter 查询失败	Lighter 조회 실패	Lighter sorgulaması başarısız oldu
Rotated Lighter L2 key	L2-ключ Lighter обновлён	Clave L2 de Lighter rotada	已轮换 Lighter L2 密钥	Lighter L2 키가 교체되었습니다	Lighter L2 anahtarı yenilendi
click Register API Key	нажмите «Зарегистрировать API-ключ»	pulsa «Registrar clave API»	请点击注册 API 密钥	API 키 등록을 클릭하세요	API Anahtarını Kaydet'e tıklayın
Register API Key	Зарегистрировать API-ключ	Registrar clave API	注册 API 密钥	API 키 등록	API Anahtarını Kaydet
Rotate L2 Key	Обновить L2-ключ	Rotar clave L2	轮换 L2 密钥	L2 키 교체	L2 Anahtarını Yenile
Approve Integrator	Одобрить интегратора	Aprobar integrador	授权集成商	통합자 승인	Entegratörü Onayla
Switch to Plus	Перейти на Plus	Cambiar a Plus	切换至 Plus	Plus로 전환	Plus'a Geç
Account tier	Уровень аккаунта	Nivel de cuenta	账户等级	계정 등급	Hesap seviyesi
Lighter Plus tier required	Требуется уровень Lighter Plus	Se requiere nivel Lighter Plus	需要 Lighter Plus 等级	Lighter Plus 등급 필요	Lighter Plus seviyesi gerekli
Lighter Plus tier (0.004% maker / 0.01% taker, 4,000 tx/min) is required for Fased integrator fees	Для комиссий интегратора Fased требуется уровень Lighter Plus (0,004% мейкер / 0,01% тейкер, 4 000 транз./мин)	Se requiere el nivel Lighter Plus (0,004% maker / 0,01% taker, 4.000 tx/min) para las comisiones de integrador de Fased	Fased 集成商费率需要 Lighter Plus 等级（0.004% 挂单 / 0.01% 吃单，4,000 笔/分钟）	Fased 통합자 수수료를 사용하려면 Lighter Plus 등급(메이커 0.004% / 테이커 0.01%, 분당 4,000 tx)이 필요합니다	Fased entegratör ücretleri için Lighter Plus seviyesi (%0,004 yapıcı / %0,01 alıcı, 4.000 işlem/dk) gereklidir
Could not switch Lighter tier	Не удалось сменить уровень Lighter	No se pudo cambiar el nivel de Lighter	无法切换 Lighter 等级	Lighter 등급을 변경할 수 없습니다	Lighter seviyesi değiştirilemedi
Could not prepare Lighter integrator challenge	Не удалось подготовить запрос интегратора Lighter	No se pudo preparar el desafío del integrador de Lighter	无法准备 Lighter 集成商签名请求	Lighter 통합자 서명 요청을 준비할 수 없습니다	Lighter entegratör doğrulaması hazırlanamadı
Test & Sync	Проверить и синхр.	Probar y sincr.	测试并同步	테스트 및 동기화	Test Et ve Eşitle
Lighter API key registered	API-ключ Lighter зарегистрирован	Clave API de Lighter registrada	Lighter API 密钥已注册	Lighter API 키가 등록되었습니다	Lighter API anahtarı kaydedildi
Could not register Lighter API key	Не удалось зарегистрировать API-ключ Lighter	No se pudo registrar la clave API de Lighter	无法注册 Lighter API 密钥	Lighter API 키를 등록할 수 없습니다	Lighter API anahtarı kaydedilemedi
Lighter integrator approved	Интегратор Lighter одобрен	Integrador de Lighter aprobado	Lighter 集成商已授权	Lighter 통합자가 승인되었습니다	Lighter entegratörü onaylandı
Could not approve Lighter integrator	Не удалось одобрить интегратора Lighter	No se pudo aprobar el integrador de Lighter	无法授权 Lighter 集成商	Lighter 통합자를 승인할 수 없습니다	Lighter entegratörü onaylanamadı
Builder fee cap	Лимит комиссии билдера	Tope de comisión del builder	构建者费用上限	빌더 수수료 한도	Builder ücret sınırı
Integrator fee / Slip	Интегратор / Проск.	Integrador / Desliz.	集成商费用 / 滑点	통합 수수료 / 슬리피지	Entegratör / Kayma
Jupiter V1 · Legacy escrow. Check availability before signing.	Jupiter V1 · Старое эскроу. Проверьте доступность до подписи.	Jupiter V1 · Depósito anterior. Comprueba la disponibilidad antes de firmar.	Jupiter V1 · 旧版托管。签名前请确认可用性。	Jupiter V1 · 이전 에스크로입니다. 서명 전 이용 가능 여부를 확인하세요.	Jupiter V1 · Eski emanet. İmzalamadan önce kullanılabilirliği kontrol edin.
Integrator fee	Комиссия интегратора	Comisión del integrador	集成商费用	통합자 수수료	Entegratör ücreti
Taker	Тейкер	Taker	吃单	테이커	Taker
Maker	Мейкер	Maker	挂单	메이커	Maker
Registered	Зарегистрирован	Registrada	已注册	등록됨	Kayıtlı
Unregistered	Не зарегистрирован	Sin registrar	未注册	미등록	Kayıtsız
L2 Public Key	Публичный L2-ключ	Clave pública L2	L2 公钥	L2 공개키	L2 Genel Anahtarı
Lighter Account	Аккаунт Lighter	Cuenta de Lighter	Lighter 账户	Lighter 계정	Lighter Hesabı
Lighter L2 API Keys	L2 API-ключи Lighter	Claves API L2 de Lighter	Lighter L2 API 密钥	Lighter L2 API 키	Lighter L2 API Anahtarları
Nonce	Nonce	Nonce	Nonce	논스	Nonce
Next nonce	След. nonce	Siguiente nonce	下一个 Nonce	다음 논스	Sonraki nonce
Collateral	Обеспечение	Colateral	保证金	담보	Teminat
L2 API key verified on Lighter	L2 API-ключ подтверждён в Lighter	Clave API L2 verificada en Lighter	L2 API 密钥已在 Lighter 验证	Lighter에서 L2 API 키가 확인되었습니다	L2 API anahtarı Lighter üzerinde doğrulandı
Register this L2 key with your Ethereum L1 wallet to enable signing	Зарегистрируйте этот L2-ключ через ваш Ethereum L1-кошелёк для подписи	Registra esta clave L2 con tu billetera Ethereum L1 para habilitar la firma	使用您的以太坊 L1 钱包注册此 L2 密钥以启用签名	서명을 활성화하려면 Ethereum L1 지갑으로 이 L2 키를 등록하세요	İmzalamayı etkinleştirmek için bu L2 anahtarını Ethereum L1 cüzdanınızla kaydedin
Key #	Ключ №	Clave #	密钥编号	키 #	Anahtar #
Public Key	Публичный ключ	Clave pública	公钥	공개키	Genel Anahtar
Vault match	Совпадает с Vault	Coincide en Vault	保险库匹配	볼트 일치	Kasa eşleşmesi
On-chain	В сети	En cadena	链上	온체인	Zincir üstü
Lighter L2 key unregistered	L2-ключ Lighter не зарегистрирован	Clave L2 de Lighter no registrada	Lighter L2 密钥未注册	Lighter L2 키가 등록되지 않았습니다	Lighter L2 anahtarı kayıtlı değil
Register	Зарегистрировать	Registrar	注册	등록	Kaydet
Market & Sentiment Heatmap	Тепловая карта рынка и настроений	Mapa de calor de mercado y sentimiento	市场与情绪热力图	시장 및 심리 히트맵	Piyasa ve Duyarlılık Isı Haritası
Asset × Catalyst Matrix	Матрица активов и катализаторов	Matriz de activos × catalizadores	资产 × 催化剂矩阵	자산 × 촉매 매트릭스	Varlık × Katalizör Matrisi
Narrative Velocity	Скорость нарратива	Velocidad de narrativa	叙事速度	내러티브 속도	Anlatı Hızı
Price 24h	Цена 24ч	Precio 24h	24h 价格	24시간 가격	24s Fiyat
Early Bull	Ранний бычий	Alcista temprano	早期看涨	초기 강세	Erken Yükseliş
Early Bear	Ранний медвежий	Bajista temprano	早期看跌	초기 약세	Erken Düşüş
Priced In	В цене	Descontado	已计价	선반영됨	Fiyatlandı
Under-Reacted	Слабая реакция	Subreacción	反应不足	과소 반응	Zayıf Tepki
Reversal	Разворот	Reversión	反转	반전	Dönüş
Risk-On	Risk-On	Risk-On	风险偏好	위험 선호	Risk İştahı
Risk-Off	Risk-Off	Risk-Off	避险模式	위험 회피	Riskten Kaçış
stories	сюжетов	historias	条快讯	건	haber
No market data yet	Данных рынка пока нет	Aún no hay datos de mercado	暂无市场数据	시장 데이터가 아직 없습니다	Henüz piyasa verisi yok
Velocity	Скорость	Velocidad	速度	속도	Hız
24h %	24ч %	24h %	24h %	24시간 %	24s %
Regime	Режим	Régimen	市场状态	국면	Rejim
Desk Templates	Шаблоны стола	Plantillas de mesa	工作台模板	데스크 템플릿	Masa Şablonları
Reset desk	Сбросить стол	Restablecer mesa	重置工作台	데스크 초기화	Masayı sıfırla
Auto-enable matching feeds	Автовключение подходящих лент	Activar fuentes automáticamente	自动启用匹配信源	관련 피드 자동 활성화	Eşleşen kaynakları otomatik aç
Add Pane	Добавить панель	Añadir panel	添加面板	패널 추가	Panel Ekle
Visuals & Heatmaps	Визуализации и карты	Visuales y mapas de calor	可视化与热力图	시각화 및 히트맵	Görseller ve Isı Haritaları
News & Streams	Новости и потоки	Noticias y flujos	新闻与直播流	뉴스 및 스트림	Haberler ve Yayınlar
Markets & Intel	Рынки и аналитика	Mercados e inteligencia	市场与情报	시장 및 인텔	Piyasalar ve İstihbarat
Follow Desk	За столом	Seguir mesa	跟随工作台	데스크 연동	Masayı İzle
Pin Filter	Закрепить фильтр	Fijar filtro	固定筛选	필터 고정	Filtreyi Sabitle
Pane settings	Настройки панели	Ajustes del panel	面板设置	패널 설정	Panel ayarları
Remove pane	Удалить панель	Quitar panel	移除面板	패널 제거	Paneli kaldır
Drag to reorder	Перетащите для сортировки	Arrastra para reordenar	拖动重新排序	드래그하여 순서 변경	Sıralamak için sürükle
Drag corner to resize	Потяните угол для размера	Arrastra la esquina para redimensionar	拖动角落调整大小	모서리를 드래그해 크기 조절	Boyutlandırmak için köşeyi sürükle
Resize pane	Изменить размер панели	Redimensionar panel	调整面板大小	패널 크기 조절	Paneli boyutlandır
Width	Ширина	Ancho	宽度	너비	Genişlik
Height	Высота	Alto	高度	높이	Yükseklik
Markets Command	Командный центр рынков	Comando de mercados	市场指挥台	마켓 커맨드	Piyasa Komuta
Crypto Alpha	Крипто Альфа	Cripto Alfa	加密 Alpha	크립토 알파	Kripto Alfa
Macro & Rates	Макро и ставки	Macro y tasas	宏观与利率	매크로 및 금리	Makro ve Faiz
Commodities & Energy	Сырьё и энергетика	Materias primas y energía	大宗商品与能源	원자재 및 에너지	Emtia ve Enerji
Geopolitics & War Room	Геополитика и штаб	Geopolítica y sala de crisis	地缘政治与战情室	지정학 및 상황실	Jeopolitik ve Durum Odası
Custom Desk	Свой стол	Mesa personalizada	自定义工作台	맞춤 데스크	Özel Masa
Odds Arbitrage	Арбитраж коэффициентов	Arbitraje de probabilidades	赔率套利	확률 차익거래	Oran Arbitrajı
Perps & Screener	Перпы и скринер	Perps y screener	永续与筛选器	무기한 및 스크리너	Perps ve Tarayıcı
DeFi TVL & Flows	DeFi TVL и потоки	DeFi TVL y flujos	DeFi TVL 与资金流	DeFi TVL 및 자금 흐름	DeFi TVL ve Akışlar
No cross-venue spreads detected	Межплощадочных спредов не найдено	No se detectaron spreads entre mercados	未检测到跨平台价差	거래소 간 스프레드가 감지되지 않았습니다	Platformlar arası fark bulunamadı
Activated	Активировано	Activado	已启用	활성화됨	Etkinleştirildi
feeds	лент	fuentes	个信源	피드	kaynak
panes	панелей	paneles	个面板	패널	panel
packs	пакетов	paquetes	个信源包	팩	paket
template packs	пакетов шаблона	paquetes de plantilla	个模板信源包	템플릿 팩	şablon paketi
Maximize	Развернуть	Maximizar	最大化	최대화	Büyüt
Upcoming	Ближайшие	Próximos	即将公布	예정	Yaklaşan
Agent Approved	Агент одобрен	Agente aprobado	代理已批准	에이전트 승인됨	Ajan Onaylı
Agent Unapproved	Агент не одобрен	Agente sin aprobar	代理未批准	에이전트 미승인	Ajan Onaysız
Matrix	Матрица	Matriz	矩阵	매트릭스	Matris
Map	Карта	Mapa	地图	지도	Harita
Study	Исследование	Estudio	研究	분석	Etüt
Arb	Арбитраж	Arb	套利	차익	Arb
Season	Сезон	Estación	季节	계절	Sezon
Breadth	Широта	Amplitud	广度	시장폭	Genişlik
Following desk topic — click to pin	Следует за темой стола — нажмите, чтобы закрепить	Sigue el tema del escritorio — clic para fijar	跟随桌面主题 — 点击固定	데스크 주제 연동 — 클릭하여 고정	Masa konusunu izliyor — sabitlemek için tıklayın
Fast lane	Быстрая лента	Vía rápida	快讯通道	패스트 레인	Hızlı hat
Buy YES	Купить YES	Comprar YES	买入 YES	YES 매수	YES Al
Buy NO	Купить NO	Comprar NO	买入 NO	NO 매수	NO Al
Open full wire	Открыть полную ленту	Abrir cinta completa	打开完整快讯	전체 뉴스 피드 열기	Tam akışı aç
Sign in Browser Wallet	Подписать в кошельке браузера	Firmar en billetera del navegador	在浏览器钱包中签名	브라우저 지갑에서 서명	Tarayıcı Cüzdanında İmzala
Choose Browser Wallet	Выберите кошелёк браузера	Elegir billetera del navegador	选择浏览器钱包	브라우저 지갑 선택	Tarayıcı Cüzdanı Seç
Not connected	Не подключён	No conectado	未连接	연결되지 않음	Bağlı değil
Drag vertically to move	Потяните вертикально для переноса	Arrastra verticalmente para mover	垂直拖动以移动	세로로 드래그하여 이동	Taşımak için dikey sürükleyin
Pick the wallet holding this address. In MetaMask, you can check multiple accounts when prompted so Hyperliquid and Lighter both sign without switching.	Выберите кошелёк с этим адресом. В MetaMask можно отметить сразу несколько счетов, чтобы Hyperliquid и Lighter работали без переключения.	Elige la billetera con esta dirección. En MetaMask puedes marcar varias cuentas al conectar para que Hyperliquid y Lighter firmen sin cambiar.	选择包含此地址的钱包。在 MetaMask 弹窗中可同时勾选多个账户，让 Hyperliquid 与 Lighter 无需切换即可签名。	이 주소가 있는 지갑을 선택하세요. MetaMask 팝업에서 여러 계정을 함께 선택하면 전환 없이 Hyperliquid와 Lighter 모두 서명할 수 있습니다.	Bu adresi içeren cüzdanı seçin. MetaMask istendiğinde birden fazla hesabı işaretleyerek Hyperliquid ve Lighter için geçiş yapmadan imzalayabilirsiniz.
Open in Browser	Открыть в браузере	Abrir en el navegador	在浏览器中打开	브라우저에서 열기	Tarayıcıda Aç
Open in Browser to sign with MetaMask / Rabby	Откройте в браузере для подписи в MetaMask / Rabby	Abre en el navegador para firmar con MetaMask / Rabby	请在浏览器中打开以使用 MetaMask / Rabby 签名	MetaMask / Rabby 서명을 위해 브라우저에서 열어주세요	MetaMask / Rabby ile imzalamak için tarayıcıda açın
Approved via browser wallet	Одобрено через кошелёк браузера	Aprobado mediante billetera del navegador	已通过浏览器钱包批准	브라우저 지갑으로 승인됨	Tarayıcı cüzdanı ile onaylandı
Ready to sign in browser wallet	Готово к подписи в кошельке браузера	Listo para firmar en la billetera del navegador	可在浏览器钱包中签名	브라우저 지갑 서명 준비됨	Tarayıcı cüzdanında imzalamaya hazır
Click Approve Agent below	Нажмите «Одобрить агента» ниже	Haz clic en Aprobar agente abajo	点击下方「批准代理」	아래 에이전트 승인을 클릭하세요	Aşağıdaki Ajanı Onayla düğmesine tıklayın
Click Approve Builder Fee below	Нажмите «Одобрить комиссию билдера» ниже	Haz clic en Aprobar tarifa de builder abajo	点击下方「批准构建者费用」	아래 빌더 수수료 승인을 클릭하세요	Aşağıdaki Builder Ücretini Onayla düğmesine tıklayın
Click Register API Key below	Нажмите «Зарегистрировать API-ключ» ниже	Haz clic en Registrar clave API abajo	点击下方「注册 API 密钥」	아래 API 키 등록을 클릭하세요	Aşağıdaki API Anahtarını Kaydet düğmesine tıklayın
Click Approve Integrator below	Нажмите «Одобрить интегратора» ниже	Haz clic en Aprobar integrador abajo	点击下方「批准集成商」	아래 통합자 승인을 클릭하세요	Aşağıdaki Entegratörü Onayla düğmesine tıklayın
Approve Builder Fee	Одобрить комиссию билдера	Aprobar tarifa de builder	批准构建者费用	빌더 수수료 승인	Builder Ücretini Onayla
Main Wallet	Основной кошелёк	Billetera principal	主钱包	메인 지갑	Ana Cüzdan
List	Список	Lista	列表	목록	Liste
Previous	Назад	Anterior	上一页	이전	Önceki
FRED Macro	Макро FRED	Macro FRED	FRED 宏观	FRED 매크로	FRED Makro
Active & Packs	Активные и пакеты	Activos y paquetes	已启用与组合包	활성 및 팩	Aktif ve Paketler
Directory	Каталог	Directorio	目录	디렉터리	Dizin
AI & APIs	ИИ и API	IA y APIs	AI 与 API	AI 및 API	YZ ve API'ler
Health & Scorecard	Статус и рейтинг	Estado y métricas	健康度与评分卡	상태 및 스코어카드	Sağlık ve Skor Kartı
English only	Только английский	Solo inglés	仅限英文	영어만	Yalnızca İngilizce
Active Feeds	Активные ленты	Fuentes activas	已启用源	활성 피드	Aktif Akışlar
Errors	Ошибки	Errores	错误	오류	Hatalar
API Credentials	Ключи API	Credenciales API	API 凭据	API 자격 증명	API Anahtarları
News & Data APIs	API новостей и данных	APIs de noticias y datos	新闻与数据 API	뉴스 및 데이터 API	Haber ve Veri API'leri
Optional API keys	Необязательные ключи API	Claves API opcionales	可选 API 密钥	선택 API 키	İsteğe bağlı API anahtarları
Optional key	Необязательный ключ	Clave opcional	可选密钥	선택 키	İsteğe bağlı anahtar
X (Twitter) List	Список X (Twitter)	Lista de X (Twitter)	X (Twitter) 列表	X (Twitter) 리스트	X (Twitter) Listesi
Free tier	Бесплатный тариф	Plan gratuito	免费额度	무료 등급	Ücretsiz plan
Cooling down	Остывание	En pausa	冷却重试中	재시도 대기	Beklemede
Self-healing cooldown	Автовосстановление (пауза)	Enfriamiento automático	自动恢复冷却中	자동 복구 대기 중	Otomatik kurtarma beklemesi
Retrying in	Повтор через	Reintentando en	重试倒计时	재시도까지	Yeniden deneme:
Retrying…	Повтор…	Reintentando…	重试中…	재시도 중…	Yeniden deneniyor…
Retry failed	Повтор не удался	Reintento fallido	重试失败	재시도 실패	Yeniden deneme başarısız
requests	запросов	solicitudes	请求	요청	istek
Daily request limit	Дневной лимит запросов	Límite diario de solicitudes	每日请求限额	일일 요청 한도	Günlük istek limiti
Daily CU budget	Дневной бюджет CU	Presupuesto diario de CU	每日 CU 配额	일일 CU 예산	Günlük CU bütçesi
24h usage	Использование за 24ч	Uso 24h	24小时用量	24시간 사용량	24s kullanım
API Secret	Секрет API	Secreto API	API 密钥 Secret	API 시크릿	API Gizli Anahtarı
Enter API secret	Введите секрет API	Introduce el secreto API	输入 API Secret	API 시크릿 입력	API gizli anahtarını girin
News AI & Translation	ИИ новостей и перевод	IA de noticias y traducción	新闻 AI 与翻译	뉴스 AI 및 번역	Haber Yapay Zeka ve Çeviri
Uses any provider you connect in AI Providers (cloud or local) for optional breaking-news thesis analysis and cached headline translation.	Использует любого провайдера, подключённого в разделе ИИ-провайдеры (облако или локально), для анализа срочных новостей и кэшированного перевода заголовков.	Usa cualquier proveedor conectado en Proveedores de IA (nube o local) para análisis de noticias y traducción de titulares en caché.	使用您在「AI 提供商」中连接的任意模型（云端或本地），进行突发新闻分析与缓存标题翻译。	AI 공급자에서 연결한 모든 모델(클라우드 또는 로컬)을 사용해 속보 분석과 캐시된 헤드라인 번역을 수행합니다.	İsteğe bağlı son dakika haber analizi ve önbellekli başlık çevirisi için AI Sağlayıcıları bölümünde bağladığınız herhangi bir modeli (bulut veya yerel) kullanır.
Manage AI Providers	ИИ-провайдеры	Gestionar proveedores IA	管理 AI 提供商	AI 공급자 관리	AI Sağlayıcılarını Yönet
Enable AI News Triage	Включить ИИ-анализ новостей	Activar análisis IA de noticias	启用 AI 新闻筛选	AI 뉴스 분석 사용	AI Haber Analizini Etkinleştir
None connected (built-in $0 scorer)	Не подключён (встроенный алгоритм $0)	Sin conectar (evaluador integrado $0)	未连接（内置 $0 规则评分）	연결되지 않음 (내장 $0 스코어러)	Bağlı değil (yerleşik $0 puanlayıcı)
Default AI Provider	ИИ-провайдер по умолчанию	Proveedor de IA predeterminado	默认 AI 提供商	기본 AI 공급자	Varsayılan AI Sağlayıcısı
Provider default	Модель провайдера	Predeterminado del proveedor	提供商默认模型	공급자 기본값	Sağlayıcı varsayılanı
Auto-translate headlines	Автоперевод заголовков	Traducir titulares automáticamente	自动翻译标题	헤드라인 자동 번역	Başlıkları otomatik çevir
Translate to	Переводить на	Traducir a	翻译为	번역 언어	Çeviri dili
No AI provider connected yet. Using built-in $0 scorer. Connect any provider in AI Providers for news analysis and translation.	ИИ-провайдер не подключён — используется встроенный алгоритм ($0). Подключите любого провайдера в ИИ-провайдерах для анализа и перевода новостей.	Aún no hay un proveedor de IA conectado. Usando evaluador integrado ($0). Conecta cualquier proveedor en Proveedores de IA para análisis y traducción.	尚未连接 AI 提供商，当前使用内置 $0 规则评分。在「AI 提供商」中连接任意模型即可启用新闻分析与翻译。	연결된 AI 공급자가 없어 내장 $0 스코어러를 사용 중입니다. 뉴스 분석과 번역을 위해 AI 공급자에서 모델을 연결하세요.	Henüz bağlı AI sağlayıcısı yok (yerleşik $0 puanlayıcı aktif). Haber analizi ve çeviri için AI Sağlayıcıları bölümünden bir model bağlayın.
Connect AI Provider	Подключить ИИ-провайдер	Conectar proveedor IA	连接 AI 提供商	AI 공급자 연결	AI Sağlayıcısı Bağla
News AI settings saved	Настройки ИИ новостей сохранены	Ajustes de IA de noticias guardados	新闻 AI 设置已保存	뉴스 AI 설정이 저장되었습니다	Haber AI ayarları kaydedildi
Translate	Перевести	Traducir	翻译	번역	Çevir
Translated	Переведено	Traducido	已翻译	번역됨	Çevrildi
Original	Оригинал	Original	原文	원문	Orijinal
Show original	Показать оригинал	Ver original	查看原文	원문 보기	Orijinali göster
Show translated	Показать перевод	Ver traducción	查看译文	번역 보기	Çeviriyi göster
Translation failed	Ошибка перевода	Error de traducción	翻译失败	번역 실패	Çeviri başarısız
Live Trading	Реальная торговля	Trading en vivo	实盘交易	실거래	Canlı İşlem
Enable Live	Включить	Activar	启用实盘	실거래 활성화	Canlıyı Etkinleştir
Pause Live	Пауза	Pausar	暂停实盘	실거래 일시중지	Canlıyı Duraklat
Live trading enabled	Реальная торговля включена	Trading en vivo activado	已启用实盘交易	실거래가 활성화되었습니다	Canlı işlem etkinleştirildi
Live trading paused	Реальная торговля приостановлена	Trading en vivo pausado	已暂停实盘交易	실거래가 일시중지되었습니다	Canlı işlem duraklatıldı
Order History	История ордеров	Historial de órdenes	历史委托	주문 내역	Emir Geçmişi
Filled / Size	Исполнено / Объём	Ejecutado / Tamaño	已成交 / 数量	체결 / 수량	Gerçekleşen / Miktar
No order history yet	История ордеров пока пуста	Aún no hay historial de órdenes	暂无历史委托	주문 내역이 없습니다	Henüz emir geçmişi yok
Margin Cancel	Отмена по марже	Cancelado por margen	保证金撤单	마진 취소	Marjin İptali
Killed	Остановлен	Detenido	已终止	중단됨	Durduruldu
Multi-wallet portfolio, positions & open orders	Портфель, позиции и ордера всех кошельков	Portafolio, posiciones y órdenes de todas las carteras	多钱包投资组合、持仓与挂单	멀티 월렛 포트폴리오, 포지션 및 미체결 주문	Çoklu cüzdan portföyü, pozisyonlar ve açık emirler
Pos	Поз	Pos	仓位	포지션	Poz
Ord	Орд	Órd	委托	주문	Emir
Position Sizer	Калькулятор позиции	Calculadora de posición	仓位计算器	포지션 계산기	Pozisyon Hesaplayıcı
Risk Position Sizer	Калькулятор риска позиции	Calculadora de tamaño por riesgo	风险仓位计算器	리스크 포지션 계산기	Risk Pozisyon Hesaplayıcı
Fast-Lane	Быстрый канал	Vía rápida	高速通道	패스트 레인	Hızlı Hat
Size slider	Ползунок объёма	Deslizador de tamaño	数量滑块	수량 슬라이더	Miktar kaydırıcısı
Size %	Объём %	Tamaño %	数量 %	수량 %	Miktar %
BBO Offset (bps)	Сдвиг от BBO (bps)	Desfase BBO (bps)	BBO 偏移 (bps)	BBO 오프셋 (bps)	BBO Sapması (bps)
Price Cap	Предел цены	Límite de precio	价格上限	가격 상한	Fiyat Limiti
Clips	Клипы	Tramos	分段数	분할 수	Dilimler
Visible Clip	Видимая часть	Tramo visible	可见单笔	표시 분할량	Görünür Dilim
Multi-TP	Мульти-TP	Multi-TP	多级止盈	다중 TP	Çoklu TP
Take Profit Targets	Цели тейк-профита	Objetivos de toma de ganancia	分批止盈目标	익절 목표	Kâr Al Hedefleri
Move SL to breakeven on TP1	Перевести SL в безубыток на TP1	Mover SL a punto de equilibrio en TP1	TP1 成交后止损移至保本	TP1 체결 시 손절을 본절로 이동	TP1 sonrası SL'yi başabaşa taşı
Chase Limit	Чейз-лимит	Límite perseguidor	追价限价单	체이스 리밋	Takip Limiti
Iceberg	Айсберг	Iceberg	冰山单	아이스버그	Buzdağı
Account Equity	Капитал счёта	Capital de la cuenta	账户权益	계정 자산	Hesap Bakiyesi
Risk ($)	Риск ($)	Riesgo ($)	风险 ($)	리스크 ($)	Risk ($)
Position Size	Размер позиции	Tamaño de posición	仓位大小	포지션 크기	Pozisyon Boyutu
Risk Amount	Сумма риска	Monto de riesgo	风险金额	리스크 금액	Risk Tutarı
Reward / Risk	Прибыль / Риск	Recompensa / Riesgo	盈亏比	손익비	Ödül / Risk
Use whole lots and at least one lot per level	Укажите целое число лотов, не менее одного на уровень	Usa lotes enteros y al menos un lote por nivel	请使用整数手，每个价位至少一手	각 가격 단계에 최소 1롯씩 정수 단위로 입력하세요	Tam lot kullanın ve her seviyeye en az bir lot ayırın
Exceeds wallet max order limit	Превышает лимит ордера кошелька	Supera el límite máximo de orden de la cartera	超出钱包单笔委托上限	지갑 최대 주문 한도 초과	Cüzdan maksimum emir sınırını aşıyor
Required margin exceeds available equity	Требуемая маржа превышает доступный капитал	El margen requerido supera el capital disponible	所需保证金超出可用权益	필요 증거금이 가용 자산을 초과합니다	Gerekli teminat kullanılabilir bakiyeyi aşıyor
Apply to Ticket	Применить к ордеру	Aplicar al ticket	应用到下单面板	주문창에 적용	Emir Biletine Uygula
Entry price must be positive	Цена входа должна быть положительной	El precio de entrada debe ser positivo	入场价格必须大于零	진입 가격은 0보다 커야 합니다	Giriş fiyatı pozitif olmalıdır
Stop loss price must be positive	Цена стоп-лосса должна быть положительной	El precio de stop loss debe ser positivo	止损价格必须大于零	손절 가격은 0보다 커야 합니다	Zarar durdur fiyatı pozitif olmalıdır
Long stop loss must be below entry price	Стоп-лосс для лонга должен быть ниже цены входа	El stop loss de un largo debe estar por debajo de la entrada	多单止损价必须低于入场价	롱 손절가는 진입가보다 낮아야 합니다	Long zarar durdur fiyatı girişin altında olmalıdır
Short stop loss must be above entry price	Стоп-лосс для шорта должен быть выше цены входа	El stop loss de un corto debe estar por encima de la entrada	空单止损价必须高于入场价	숏 손절가는 진입가보다 높아야 합니다	Short zarar durdur fiyatı girişin üstünde olmalıdır
Risk amount must be positive	Сумма риска должна быть положительной	El monto de riesgo debe ser positivo	风险金额必须大于零	리스크 금액은 0보다 커야 합니다	Risk tutarı pozitif olmalıdır
Computed size rounds below minimum lot precision	Расчётный объём ниже минимального шага лота	El tamaño calculado es menor que la precisión mínima del lote	计算数量低于最小下单精度	계산된 수량이 최소 주문 단위보다 작습니다	Hesaplanan boyut minimum lot hassasiyetinin altında
Tier	Уровень	Nivel	级别	등급	Seviye
All tiers	Все уровни	Todos los niveles	全部级别	모든 등급	Tüm seviyeler
Tier 1 Wires	Уровень 1 · Агентства	Nivel 1 · Agencias	一级 · 权威通讯社	1등급 · 주요 통신사	Seviye 1 · Ajanslar
Tier 2 Established	Уровень 2 · Ведущие СМИ	Nivel 2 · Consolidados	二级 · 主流财经媒体	2등급 · 주요 언론	Seviye 2 · Ana Akım
Tier 3 Specialty	Уровень 3 · Профильные	Nivel 3 · Especializados	三级 · 垂直行业媒体	3등급 · 전문 매체	Seviye 3 · Uzman
Noise	Шум	Ruido	噪音	노이즈	Gürültü
Mute noisy	Отключить шумные	Silenciar ruidosos	静音噪音源	노이즈 소스 음소거	Gürültülüleri sustur
Muted noisy sources	Отключено шумных источников	Fuentes ruidosas silenciadas	已静音噪音源	노이즈 소스 음소거됨	Gürültülü kaynaklar susturuldu
Ranks each feed by speed (first to break), cross-publisher corroboration, and noise rate so you can mute noisy wires in one click.	Оценивает каждый источник по скорости (первым сообщил), подтверждению другими СМИ и доле шума, чтобы отключать шумные ленты в один клик.	Clasifica cada fuente por velocidad (primero en informar), corroboración cruzada y tasa de ruido para silenciar fuentes ruidosas en un clic.	按首发速度、跨媒体印证率和噪音率对每个信源评级，方便一键静音噪音源。	속보 속도, 교차 검증률, 노이즈 비율로 각 피드를 평가해 클릭 한 번으로 노이즈 소스를 음소거할 수 있습니다.	Her kaynağı hız (ilk duyuran), çapraz doğrulama ve gürültü oranına göre sıralar; gürültülü kaynakları tek tıkla susturabilirsiniz.
Earnings	Отчётность	Resultados	财报	실적	Bilanço
FX & Metals	Валюты и металлы	Divisas y metales	外汇与贵金属	외환 및 귀금속	Döviz ve Metaller
Solana OHLCV	Свечи Solana OHLCV	Velas Solana OHLCV	Solana OHLCV 行情	Solana OHLCV 캔들	Solana OHLCV
Real-time market headlines, US stock & company news, earnings catalysts, and macro events. Free tier includes 60 req/min.	Рыночные заголовки в реальном времени, новости акций США, отчётности и макрособытия. Бесплатный тариф: 60 запр./мин.	Titulares en tiempo real, noticias de acciones de EE. UU., resultados y eventos macro. Plan gratuito: 60 req/min.	实时市场头条、美股及公司新闻、财报催化和宏观事件。免费版含每分钟 60 次请求。	실시간 시장 헤드라인, 미국 주식·기업 뉴스, 실적 촉매 및 거시 이벤트. 무료 플랜 분당 60회 제공.	Gerçek zamanlı piyasa başlıkları, ABD hisse ve şirket haberleri, bilanço katalizörleri ve makro olaylar. Ücretsiz katman 60 istek/dk içerir.
Global multi-language financial news API with pre-tagged stock, ETF, forex, and crypto entities plus built-in sentiment.	Глобальный мультиязычный API финансовых новостей с разметкой акций, ETF, валют, крипто и встроенным сентиментом.	API global multilingüe de noticias financieras con etiquetas de acciones, ETF, forex y cripto más sentimiento integrado.	支持多语言的全球财经新闻 API，自带股票、ETF、外汇、加密实体标签及情绪评分。	주식·ETF·외환·크립토 엔티티 태그와 감성 점수가 포함된 글로벌 다국어 금융 뉴스 API.	Hisse, ETF, döviz ve kripto varlık etiketleri ile yerleşik duygu analizi sunan çok dilli küresel finans haber API'si.
Global equities news, earnings calendar, analyst upgrades/downgrades, and stock fundamentals across US & international markets.	Новости мировых акций, календарь отчётности, рейтинги аналитиков и фундаментальные данные по США и миру.	Noticias globales de acciones, calendario de resultados, calificaciones de analistas y fundamentales en EE. UU. y el mundo.	覆盖美股与国际市场的全球股票新闻、财报日历、分析师评级及基本面数据。	미국 및 글로벌 주식 뉴스, 실적 캘린더, 애널리스트 투자의견 및 기업 펀더멘털 데이터.	ABD ve uluslararası piyasalarda küresel hisse haberleri, bilanço takvimi, analist notları ve temel veriler.
Global stock, ETF, FX, and commodities quotes and candles covering international exchanges alongside US tickers.	Котировки и свечи акций, ETF, валют и сырья с международных и американских бирж.	Cotizaciones y velas de acciones, ETF, divisas y materias primas en bolsas internacionales y de EE. UU.	覆盖美国及国际交易所的全球股票、ETF、外汇与大宗商品报价和 K 线数据。	미국 및 해외 거래소의 글로벌 주식·ETF·외환·원자재 시세 및 캔들 데이터.	ABD hisseleriyle birlikte uluslararası borsalardaki küresel hisse, ETF, döviz ve emtia fiyat ve mum verileri.
Institutional US stocks, options, indices, and Benzinga/publisher reference news API (formerly Polygon.io).	Институциональный API по акциям США, опционам, индексам и новостям Benzinga (ранее Polygon.io).	API institucional de acciones de EE. UU., opciones, índices y noticias de Benzinga (antes Polygon.io).	机构级美股、期权、指数与 Benzinga 参考新闻 API（原 Polygon.io）。	기관급 미국 주식·옵션·지수 및 Benzinga 뉴스 레퍼런스 API (구 Polygon.io).	Kurumsal ABD hisse, opsiyon, endeks ve Benzinga/yayıncı referans haber API'si (eski Polygon.io).
Real-time Benzinga breaking news WebSocket and US stock market data. Free paper API keys supported.	WebSocket срочных новостей Benzinga и рыночные данные акций США. Поддерживаются бесплатные paper-ключи.	WebSocket de noticias de última hora de Benzinga y datos bursátiles de EE. UU. Compatible con claves paper gratuitas.	实时 Benzinga 突发新闻 WebSocket 与美股行情数据，支持免费模拟盘 API 密钥。	실시간 Benzinga 속보 WebSocket 및 미국 주식 시장 데이터. 무료 모의투자 API 키 지원.	Gerçek zamanlı Benzinga son dakika haber WebSocket'i ve ABD hisse piyasası verileri. Ücretsiz deneme API anahtarları desteklenir.
Agenda	Повестка	Agenda	日程	일정	Gündem
Tomorrow	Завтра	Mañana	明天	내일	Yarın
Expand story	Развернуть новость	Expandir noticia	展开快讯详情	기사 펼치기	Haberi genişlet
Collapse story	Свернуть новость	Contraer noticia	收起快讯详情	기사 접기	Haberi daralt
Mentions (log) · 24h Move · Click bubble to trade	Упоминания (лог.) · Изм. 24ч · Нажмите для сделки	Menciones (log) · Cambio 24h · Clic para operar	提及热度（对数）· 24h 涨跌 · 点击气泡交易	언급량(로그) · 24시간 등락 · 버블 클릭해 거래	Bahsedilme (log) · 24s Değişim · İşlem için baloncuğa tıkla
ETFs	ETF	ETFs	ETF	ETF	ETF'ler
RWA	RWA	RWA	真实资产	RWA	RWA
Data & Paper	Данные и бумага	Datos y Papel	数据与模拟	데이터 및 모의	Veri ve Deneme
Search Solana tokens, stocks, RWAs, or paste mint	Поиск токенов Solana, акций, RWA или адрес минта	Buscar tokens Solana, acciones, RWA o pegar mint	搜索 Solana 代币、股票、RWA 或粘贴合约地址	Solana 토큰, 주식, RWA 검색 또는 민트 붙여넣기	Solana token, hisse, RWA ara veya mint yapıştır
Search pool or token on chain	Поиск пула или токена в сети	Buscar pool o token en cadena	搜索链上池子或代币	온체인 풀 또는 토큰 검색	Zincirde havuz veya token ara
Multi-Chain DEX	Мультичейн DEX	DEX Multicadena	多链 DEX	멀티체인 DEX	Çoklu Zincir DEX
Upload CSV/JSON candles in Data & APIs -> Custom CSV	Загрузите CSV/JSON свечи в Данные и API -> Пользовательский CSV	Sube velas CSV/JSON en Datos y APIs -> CSV personalizado	在数据与 API -> 自定义 CSV 中上传 CSV/JSON K线	데이터 및 API -> 사용자 지정 CSV에서 CSV/JSON 캔들을 업로드하세요	Veri ve API'ler -> Özel CSV bölümünden CSV/JSON mumları yükleyin
Free · Public	Бесплатно · Публичный	Gratis · Público	免费 · 公开	무료 · 공개	Ücretsiz · Herkese Açık
Authentication	Аутентификация	Autenticación	认证	인증	Kimlik Doğrulama
DEX 24h	DEX 24ч	DEX 24h	DEX 24小时	DEX 24시간	DEX 24s
Fees 24h	Комиссии 24ч	Comisiones 24h	费用 24小时	수수료 24시간	Ücretler 24s
Top DEX Volume (24h)	Топ объёмов DEX (24ч)	Mayor volumen DEX (24h)	DEX 24小时成交量榜	상위 DEX 거래량 (24시간)	En Yüksek DEX Hacmi (24s)
Top Protocol Fees (24h)	Топ комиссий протоколов (24ч)	Mayores comisiones de protocolos (24h)	协议 24小时费用榜	상위 프로토콜 수수료 (24시간)	En Yüksek Protokol Ücretleri (24s)
U.S. Treasury Yield Curve	Кривая доходности казначейства США	Curva de rendimientos del Tesoro de EE. UU.	美国国债收益率曲线	미국 국채 수익률 곡선	ABD Hazine Getiri Eğrisi
Spot ETF Net Flows	Чистые потоки спот-ETF	Flujos netos de ETF Spot	现货 ETF 净流入	현물 ETF 순유입	Spot ETF Net Akışları
CFTC COT Positioning	Позиции CFTC COT	Posicionamiento CFTC COT	CFTC COT 机构持仓	CFTC COT 포지셔닝	CFTC COT Pozisyonları
Bitcoin On-Chain	Ончейн Bitcoin	Bitcoin On-Chain	比特币链上数据	비트코인 온체인	Bitcoin Zincir Üstü
Mempool Fees	Комиссии мемпула	Comisiones del mempool	内存池费率	멤풀 수수료	Mempool Ücretleri
Hashrate	Хешрейт	Tasa de hash	算力	해시레이트	Hash Oranı
Difficulty Retarget	Перерасчёт сложности	Ajuste de dificultad	难度调整	난이도 조정	Zorluk Ayarı
Probe failed	Проверка не удалась	Error de prueba	探测失败	연결 테스트 실패	Bağlantı testi başarısız
Docs	Документация	Docs	文档	문서	Belgeler
Chain	Сеть	Cadena	链	체인	Zincir
Pane	Панель	Panel	面板	패널	Panel
Empty desk	Пустая панель	Escritorio vacío	空白工作台	빈 데스크	Boş masa
Mood	Фон	Ánimo	情绪	심리	Duygu
Calendar & Macro	Календарь и макро	Calendario y macro	日历与宏观	캘린더 및 매크로	Takvim ve Makro
Binance Futures unavailable in this region. Spot feed active.	Фьючерсы Binance недоступны в этом регионе. Спот-лента активна.	Binance Futures no está disponible en esta región. Feed Spot activo.	此地区无法访问 Binance 合约，现货行情已启用。	이 지역에서는 Binance 선물을 사용할 수 없습니다. 현물 피드가 활성화되어 있습니다.	Binance Vadeli İşlemler bu bölgede kullanılamıyor. Spot akışı aktif.
Spot ETF Activity	Активность спотовых ETF	Actividad de ETF spot	现货 ETF 交易动态	현물 ETF 거래 동향	Spot ETF Aktivitesi
Closed Trades	Закрытые сделки	Operaciones cerradas	已平仓交易	종료된 거래	Kapalı İşlemler
News filter	Фильтр новостей	Filtro de noticias	新闻筛选	뉴스 필터	Haber filtresi
Calendar impact	Важность календаря	Impacto del calendario	日历重要性	캘린더 중요도	Takvim etkisi
Orderflow & Structure	Поток заявок и структура	Flujo de órdenes y estructura	订单流与结构	오더플로우 및 구조	Emir Akışı ve Yapı
Book	Стакан	Libro	盘口	호가창	Defter
Grouping	Шаг цены	Agrupación	聚合步长	호가 단위	Gruplama
Liqs	Ликв.	Liqs	爆仓	청산	Likid.
Min size	Мин. объем	Tamaño mín.	最小金额	최소 규모	Min boyut
Enable Deribit Options in Data & APIs to view live gamma exposure, call/put walls & IV term structure.	Включите Deribit Options в разделе «Данные и API», чтобы видеть гамма-экспозицию, уровни колл/пут и кривую IV.	Activa Deribit Options en Datos y API para ver exposición gamma, muros call/put y estructura temporal de IV.	在「数据与 API」中启用 Deribit 期权以查看实时 Gamma 敞口、看涨/看跌墙和 IV 期限结构。	데이터 및 API에서 Deribit 옵션을 활성화하면 실시간 감마 노출, 콜/풋 벽 및 IV 기간 구조를 볼 수 있습니다.	Canlı gamma maruziyeti, alım/satım duvarları ve IV vade yapısını görmek için Veri ve API'ler bölümünden Deribit Opsiyonlarını etkinleştirin.
Enable Deribit	Включить Deribit	Activar Deribit	启用 Deribit	Deribit 활성화	Deribit'i Etkinleştir
Add pane	Добавить панель	Añadir panel	添加面板	패널 추가	Panel ekle
Dock	Док	Dock	停靠	도크	Yerleşim
Orderbook	Стакан	Libro	盘口	호가창	Emir Defteri
Copilot	Копилот	Copiloto	副驾驶	코파일럿	Kopilot
Objects	Объекты	Objetos	对象	개체	Nesneler
TV	ТВ	TV	电视	TV	TV
Studio	Студия	Estudio	工作室	스튜디오	Stüdyo
Panes	Панели	Paneles	面板	패널	Paneller
Scalper	Скальпер	Scalper	剥头皮	스캘퍼	Scalper
Multi-Chart	Мультиграфик	Multigráfico	多图表	멀티 차트	Çoklu Grafik
No panes open in this terminal	В этом терминале нет открытых панелей	No hay paneles abiertos en esta terminal	此终端中没有打开的面板	이 터미널에 열린 패널이 없습니다	Bu terminalde açık panel yok
Pop out	Вынести	Abrir aparte	弹出窗口	새 창으로 열기	Ayrı pencerede aç
Add Chart	Добавить график	Añadir gráfico	添加图表	차트 추가	Grafik Ekle
Liq Levels	Уровни ликв.	Niveles de liq.	清算位	청산 레벨	Likidasyon Seviyeleri
Structure (SMC)	Структура (SMC)	Estructura (SMC)	市场结构 (SMC)	시장 구조 (SMC)	Yapı (SMC)
TP / SL	TP / SL	TP / SL	止盈 / 止损	TP / SL	TP / SL
Clean chart, bottom positions dock & right execution rail	Чистый график, нижняя панель позиций и правая панель торговли	Gráfico limpio, dock inferior de posiciones y panel derecho	简洁图表、底部持仓栏与右侧执行面板	깔끔한 차트, 하단 포지션 도크 및 우측 실행 패널	Sade grafik, alt pozisyon paneli ve sağ işlem çubuğu
Chart, split Orderbook & Tape + fast execution ticket	График, раздельный стакан и лента сделок + быстрая заявка	Gráfico, libro y cinta separados + ticket de ejecución rápida	图表、独立盘口与成交带 + 快速下单面板	차트, 분리된 호가창·체결창 및 빠른 주문 티켓	Grafik, ayrık Emir Defteri ve İşlem Akışı + hızlı emir bileti
Chart with Calendar, Wire, Heatmap, Pulse & Ticket	График с календарём, лентой новостей, картой, пульсом и заявкой	Gráfico con calendario, noticias, mapa de calor, pulso y ticket	图表搭配日历、快讯、热力图、脉搏与下单面板	캘린더, 속보, 히트맵, 펄스 및 티켓이 포함된 차트	Takvim, Haber Akışı, Isı Haritası, Nabız ve Emir Biletli Grafik
4 synced charts with Positions & Ticket (add up to 18)	4 синхронизированных графика с позициями и заявкой (до 18)	4 gráficos sincronizados con posiciones y ticket (hasta 18)	4 个同步图表配持仓与下单（最多可添加 18 个）	포지션·티켓과 동기화된 4개 차트 (최대 18개 추가)	Pozisyonlar ve Emir Bileti ile 4 senkron grafik (18'e kadar ekle)
Chart with AI Copilot, Alerts, Tasks & Journal	График с ИИ-копилотом, алертами, задачами и журналом	Gráfico con Copiloto IA, alertas, tareas y diario	图表搭配 AI 副驾驶、警报、任务与交易日志	AI 코파일럿, 알림, 작업 및 저널이 포함된 차트	AI Kopilot, Uyarılar, Görevler ve Günlük ile Grafik
Interactive price chart with indicators, drawings & overlays	Интерактивный график цены с индикаторами, разметкой и слоями	Gráfico interactivo de precios con indicadores, dibujos y capas	带指标、绘图与图层的交互式价格图表	지표, 드로잉 및 오버레이가 포함된 인터랙티브 가격 차트	Göstergeler, çizimler ve katmanlarla etkileşimli fiyat grafiği
Order ticket with leverage, brackets & fast-lane routing	Тикет заявок с плечом, TP/SL и быстрой маршрутизацией	Ticket de órdenes con apalancamiento, brackets y ruta rápida	支持杠杆、止盈止损与极速通道的下单面板	레버리지, 브래킷 및 고속 라우팅 주문 티켓	Kaldıraç, TP/SL ve hızlı yönlendirmeli emir bileti
Open positions, resting orders, triggers, TWAP & fills	Открытые позиции, лимитные ордера, триггеры, TWAP и сделки	Posiciones abiertas, órdenes, disparadores, TWAP y ejecuciones	持仓、挂单、触发单、TWAP 与成交记录	미결 포지션, 미체결 주문, 트리거, TWAP 및 체결 내역	Açık pozisyonlar, bekleyen emirler, tetikleyiciler, TWAP ve gerçekleşmeler
Click-to-trade live bid/ask depth ladder with spread	Интерактивный стакан бид/аск со спредом в один клик	Escalera de profundidad bid/ask en vivo con clic para operar	带点差的一键点击下单实时买卖盘口	스프레드 포함 원클릭 호가 심도 사다리	Spread göstergeli tek tıkla işlem yapılan canlı derinlik merdiveni
Live trades & liquidations feed with USD size filter	Лента сделок и ликвидаций в реальном времени с фильтром по USD	Cinta en vivo de operaciones y liquidaciones con filtro USD	带美元规模筛选的实时成交与爆仓流	USD 규모 필터가 있는 실시간 체결 및 청산 피드	USD boyut filtreli canlı işlemler ve likidasyon akışı
Cross-venue OI, funding & Spot vs Perp CVD flow	Сводный OI, фандинг и поток Spot vs Perp CVD по биржам	OI cruzado, financiación y flujo Spot vs Perp CVD	跨平台持仓量、资金费率及现货/永续 CVD 流	거래소 통합 OI, 펀딩비 및 현물 대비 무기한 CVD 흐름	Borsalar arası OI, fonlama ve Spot/Vadeli CVD akışı
Gamma exposure, call/put walls, max pain & IV term curve	Гамма-экспозиция, стены колл/пут, max pain и кривая IV	Exposición gamma, muros call/put, max pain y curva IV	Gamma 敞口、看涨/看跌墙、最大痛点与 IV 期限曲线	감마 노출, 콜/풋 벽, 맥스 페인 및 IV 기간 곡선	Gamma maruziyeti, call/put duvarları, max pain ve IV vade eğrisi
Categorized multi-venue watchlist with live quotes	Список наблюдения по категориям и биржам с живыми котировками	Lista de seguimiento por categorías con cotizaciones en vivo	带实时行情的分类多平台自选列表	실시간 시세가 포함된 카테고리별 멀티 거래소 관심목록	Canlı fiyatlı kategorize çoklu borsa izleme listesi
Price alerts & live autonomous task pulses	Ценовые алерты и пульс автономных задач в реальном времени	Alertas de precio y pulsos de tareas autónomas en vivo	价格警报与实时自动化任务动态	가격 알림 및 실시간 자율 작업 펄스	Fiyat uyarıları ve canlı otonom görev akışları
Chart-aware AI analyst with trade & task drafts	ИИ-аналитик с пониманием графика и черновиками сделок и задач	Analista IA con contexto del gráfico y borradores de órdenes	感知图表的 AI 分析师，支持交易与任务草稿	차트를 이해하는 AI 애널리스트 및 거래·작업 초안	Grafiği okuyan, işlem ve görev taslağı oluşturan AI analist
Active chart layers, indicators & drawings tree	Дерево активных слоёв, индикаторов и разметки графика	Árbol de capas activas, indicadores y dibujos del gráfico	当前图表图层、指标与绘图对象树	활성 차트 레이어, 지표 및 드로잉 개체 트리	Aktif grafik katmanları, göstergeler ve çizimler ağacı
Recent live & paper trades with 1-click chart replay	Недавние реальные и учебные сделки с повтором на графике в 1 клик	Operaciones reales y en papel recientes con repetición en 1 clic	近期实盘与模拟交易，支持一键图表回放	원클릭 차트 리플레이가 가능한 최근 실거래·모의거래	Tek tıkla grafik tekrarlı son gerçek ve kağıt işlemler
Running trading bots & scheduled task controls	Управление запущенными торговыми ботами и плановыми задачами	Control de bots de trading activos y tareas programadas	运行中的交易机器人与定时任务控制	실행 중인 트레이딩 봇 및 예약 작업 제어	Çalışan işlem botları ve zamanlanmış görev kontrolleri
Real-time breaking headlines with clickable tickers	Срочные новости в реальном времени с кликабельными тикерами	Titulares de última hora en tiempo real con tickers clicables	带可点击标的的实时突发新闻快讯	클릭 가능한 티커가 포함된 실시간 속보 헤드라인	Tıklanabilir sembollü gerçek zamanlı son dakika başlıkları
Economic calendar with Macro Blackout task gates	Экономический календарь с защитными паузами для задач	Calendario económico con bloqueos macro para tareas	带宏观黑窗任务门控的经济日历	매크로 블랙아웃 작업 게이트가 있는 경제 캘린더	Makro kesinti görev geçitli ekonomik takvim
Market & sentiment treemap across major assets	Тепловая карта рынка и настроений по основным активам	Mapa de mercado y sentimiento de los principales activos	主要资产的市场与情绪热力树图	주요 자산 전반의 시장 및 심리 히트맵	Ana varlıklar genelinde piyasa ve duyarlılık ısı haritası
Asset catalyst divergence matrix across headlines	Матрица расхождений катализаторов активов по новостям	Matriz de divergencia de catalizadores por activo	跨新闻头条的资产催化背离矩阵	헤드라인 기반 자산 촉매 다이버전스 매트릭스	Başlıklar arası varlık katalizör ayrışma matrisi
Market regime gauge & 4D sentiment micro-bars	Индикатор рыночного режима и 4D-полосы настроений	Indicador de régimen de mercado y microbarras de sentimiento 4D	市场状态仪表盘与 4D 情绪微柱图	시장 레짐 게이지 및 4D 심리 마이크로 바	Piyasa rejimi göstergesi ve 4D duyarlılık mikro çubukları
Global financial news streams (zero iframes on standby)	Глобальные финансовые телеканалы (0 iframe в режиме ожидания)	Canales globales de noticias financieras (cero iframes en espera)	全球财经新闻直播（待机零 iframe）	글로벌 금융 뉴스 스트림 (대기 시 iframe 없음)	Küresel finans haber yayınları (beklemede sıfır iframe)
Global situation map & strategic chokepoints	Глобальная карта обстановки и стратегических узлов	Mapa global de situación y puntos estratégicos	全球态势地图与战略咽喉要道	글로벌 상황 지도 및 전략적 요충지	Küresel durum haritası ve stratejik geçiş noktaları
Live Polymarket YES/NO odds & quick trade	Живые коэффициенты Polymarket ДА/НЕТ и быстрая сделка	Cuotas SÍ/NO en vivo de Polymarket y operación rápida	Polymarket 实时 YES/NO 赔率与快捷下单	실시간 Polymarket YES/NO 확률 및 빠른 거래	Canlı Polymarket EVET/HAYIR oranları ve hızlı işlem
English	Английский	Inglés	英语	영어	İngilizce
Manage feeds & languages	Управление лентами и языками	Gestionar fuentes e idiomas	管理信息源与语言	피드 및 언어 관리	Akışları ve dilleri yönet
Add tab to pane	Добавить вкладку в панель	Añadir pestaña al panel	向面板添加标签页	패널에 탭 추가	Panele sekme ekle
Close tab	Закрыть вкладку	Cerrar pestaña	关闭标签页	탭 닫기	Sekmeyi kapat
Pane tabs	Вкладки панели	Pestañas del panel	面板标签页	패널 탭	Panel sekmeleri
Under	Недооцен.	Rezagado	滞后	저반응	Tepkisiz
Quiet	Тихо	Tranquilo	平静	조용	Sessiz
Click bubble to trade	Нажмите на пузырёк для торговли	Haz clic en la burbuja para operar	点击气泡进行交易	버블을 클릭해 거래	İşlem yapmak için balona tıklayın
Index	Индекс	Índice	指数价	인덱스	Endeks
Max Leverage	Макс. плечо	Apalancamiento máx.	最大杠杆	최대 레버리지	Maks. Kaldıraç
Cross-Venue	Межбиржевой	Multi-mercado	跨所聚合	교차 거래소	Çoklu Borsa
Region-restricted	Ограничено по региону	Restringido por región	地区受限	지역 제한됨	Bölge kısıtlı
Annualized	Годовых	Anualizado	年化	연환산	Yıllıklandırılmış
24h Volume	Объём 24ч	Volumen 24h	24h 成交量	24시간 거래량	24s Hacim
Market stats, funding countdown & cross-venue OI/CVD/liqs	Статистика рынка, таймер фандинга и межбиржевой OI/CVD/ликв.	Estadísticas de mercado, cuenta regresiva de funding y OI/CVD/liqs	市场统计、资金费率倒计时与跨所 OI/CVD/强平	시장 통계, 펀딩 카운트다운 및 교차 거래소 OI/CVD/청산	Piyasa istatistikleri, fonlama geri sayımı ve çoklu borsa OI/CVD/tasfiye
Mirror crosshair time across all charts in a multi-chart grid	Синхронизировать перекрестие на всех графиках сетки	Sincronizar el cursor en todos los gráficos de la cuadrícula	在多图网格的所有图表之间同步十字光标时间	멀티 차트 그리드의 모든 차트에 십자선 시간 동기화	Çoklu grafik ızgarasındaki tüm grafiklerde artı imleci zamanını senkronize et
Keep all charts in a multi-chart grid on the same ticker	Синхронизировать тикер на всех графиках сетки	Mantener todos los gráficos de la cuadrícula en el mismo símbolo	将多图网格中的所有图表保持在同一标的	멀티 차트 그리드의 모든 차트를 동일한 종목으로 유지	Çoklu grafik ızgarasındaki tüm grafikleri aynı sembolde tut
Keep all charts in a multi-chart grid on the same timeframe	Синхронизировать таймфрейм на всех графиках сетки	Mantener todos los gráficos de la cuadrícula en la misma temporalidad	将多图网格中的所有图表保持在同一周期	멀티 차트 그리드의 모든 차트를 동일한 시간봉으로 유지	Çoklu grafik ızgarasındaki tüm grafikleri aynı zaman diliminde tut
Sync symbol and timeframe across browser tabs in the same color group (via Open in new tab)	Синхронизировать тикер и таймфрейм между вкладками одной цветовой группы (Открыть в новой вкладке)	Sincronizar símbolo y temporalidad entre pestañas del mismo grupo de color (Abrir en nueva pestaña)	在相同颜色分组的浏览器标签页之间同步标的和周期（通过在新标签页打开）	같은 색상 그룹의 브라우저 탭 간 종목 및 시간봉 동기화(새 탭에서 열기)	Aynı renk grubundaki tarayıcı sekmeleri arasında sembol ve zaman dilimini senkronize et (Yeni sekmede aç)
Keep this tab independent from other browser tabs	Не синхронизировать эту вкладку с другими вкладками	Mantener esta pestaña independiente de otras pestañas	保持此标签页与其他浏览器标签页独立	이 탭을 다른 브라우저 탭과 독립적으로 유지	Bu sekmeyi diğer tarayıcı sekmelerinden bağımsız tut
Restore this workspace to its default layout, panes, and settings	Сбросить рабочую область к макету, панелям и настройкам по умолчанию	Restaurar este espacio de trabajo a su diseño, paneles y ajustes predeterminados	将此工作区恢复为默认布局、面板和设置	이 작업 공간을 기본 레이아웃, 패널 및 설정으로 복원	Bu çalışma alanını varsayılan düzene, panellere ve ayarlara sıfırla
Reset workspace	Сбросить рабочую область	Restablecer espacio	重置工作区	작업 공간 재설정	Çalışma alanını sıfırla
Filter by exchange	Фильтр по бирже	Filtrar por mercado	按交易所筛选	거래소별 필터	Borsaya göre filtrele
All exchanges	Все биржи	Todos los mercados	全部交易所	모든 거래소	Tüm borsalar
Exchange	Биржа	Mercado	交易所	거래소	Borsa
Ticker or mint	Тикер или mint-адрес	Símbolo o mint	代码或代币地址	티커 또는 민트 주소	Sembol veya mint
Paste Solana mint address	Вставьте mint-адрес Solana	Pega la dirección mint de Solana	粘贴 Solana 代币地址	Solana 민트 주소 붙여넣기	Solana mint adresini yapıştırın
Search BTC, NVDA, SOLUSDT, EURUSD, or paste mint	Поиск BTC, NVDA, SOLUSDT, EURUSD или вставьте mint	Buscar BTC, NVDA, SOLUSDT, EURUSD o pegar mint	搜索 BTC、NVDA、SOLUSDT、EURUSD 或粘贴代币地址	BTC, NVDA, SOLUSDT, EURUSD 검색 또는 민트 붙여넣기	BTC, NVDA, SOLUSDT, EURUSD arayın veya mint yapıştırın
Matching tickers	Подходящие тикеры	Símbolos coincidentes	匹配的标的	일치하는 티커	Eşleşen semboller
Resolving Solana token...	Поиск токена Solana...	Resolviendo token de Solana...	正在解析 Solana 代币...	Solana 토큰 조회 중...	Solana token çözümleniyor...
Paper Account	Демо-счёт	Cuenta Paper	模拟账户	모의 계좌	Kağıt Hesap
Ideas & Playbook	Идеи и правила	Ideas y Playbook	交易想法与手册	아이디어 및 플레이북	Fikirler ve Oyun Kitabı
Ledger scope	Режим журнала	Ámbito del registro	账本范围	원장 범위	Defter kapsamı
Open Positions	Открытые позиции	Posiciones abiertas	当前持仓	오픈 포지션	Açık Pozisyonlar
No open positions in this scope.	Нет открытых позиций в этом фильтре.	Sin posiciones abiertas en este ámbito.	此范围内暂无持仓。	이 범위에 열린 포지션이 없습니다.	Bu kapsamda açık pozisyon yok.
Open in Trade	Открыть в Trade	Abrir en Trade	在交易页打开	거래에서 열기	İşlemde Aç
Qty	Кол-во	Cant.	数量	수량	Miktar
Setup & Tags	Сетап и теги	Setup y etiquetas	策略与标签	셋업 및 태그	Kurulum ve Etiketler
Filter ideas	Фильтр идей	Filtrar ideas	筛选交易想法	아이디어 필터	Fikirleri filtrele
Idea status	Статус идеи	Estado de la idea	想法状态	아이디어 상태	Fikir durumu
Played Out	Отработано	Completada	已兑现	완료됨	Gerçekleşti
Invalidated	Отменено	Invalidada	已失效	무효화됨	Geçersiz
New idea	Новая идея	Nueva idea	新建想法	새 아이디어	Yeni fikir
Invalidation	Отмена идеи	Invalidación	失效价	무효화	Geçersiz kılma
Send to Trade Ticket	В ордер Trade	Enviar al ticket	发送到交易单	거래 티켓으로 보내기	İşlem Biletine Gönder
No playbook rules recorded yet.	Правила торговли пока не добавлены.	Aún no hay reglas registradas.	尚未记录交易手册规则。	아직 기록된 플레이북 규칙이 없습니다.	Henüz kayıtlı oyun kitabı kuralı yok.
Edit idea	Редактировать идею	Editar idea	编辑想法	아이디어 편집	Fikri düzenle
Idea title	Название идеи	Título de la idea	想法标题	아이디어 제목	Fikir başlığı
e.g. BTC reclaim above 4h VWAP	напр. Возврат BTC выше 4ч VWAP	ej. BTC recupera el VWAP de 4h	例如：BTC 重新站上 4h VWAP	예: BTC 4시간 VWAP 회복	örn. BTC 4s VWAP üzeri geri kazanım
Thesis & notes	Тезис и заметки	Tesis y notas	交易逻辑与笔记	논거 및 메모	Tez ve notlar
Capture trade setups, thesis notes, and entry/target/invalidation levels here, then send them straight to the Trade Ticket.	Фиксируйте идеи, заметки и уровни входа/цели/отмены, а затем отправляйте их в ордер Trade в один клик.	Registra setups, notas y niveles de entrada/objetivo/invalidación y envíalos directo al ticket de Trade.	在此记录交易想法、逻辑笔记及入场/目标/失效价位，并一键发送至交易单。	여기에 매매 셋업, 메모 및 진입/목표/무효화 가격을 기록하고 거래 티켓으로 바로 보내세요.	İşlem kurulumlarını, tez notlarını ve giriş/hedef/geçersiz kılma seviyelerini buraya kaydedip doğrudan İşlem Biletine gönderin.
Context, catalyst, confirmation trigger, and risk plan	Контекст, катализатор, триггер входа и риск-план	Contexto, catalizador, disparador de confirmación y plan de riesgo	背景、催化剂、确认信号与风控计划	맥락, 촉매, 확인 트리거 및 리스크 계획	Bağlam, katalizör, onay tetikleyicisi ve risk planı
Fixed-Range VP	Фикс. профиль объёма	Perfil de vol. fijo	固定区间成交量分布	고정 구간 거래량 프로필	Sabit Aralık Hacim Profili
Liq Heatmap	Карта ликвидаций	Mapa de liquidaciones	清算热力图	청산 히트맵	Likidasyon Isı Haritası
On-Candle Footprint	Футпринт на свечах	Footprint en velas	K线足迹图	캔들 풋프린트	Mum Üstü Ayak İzi
Fair Value Gaps (FVG)	Разрывы FVG	Brechas FVG	公允价值缺口 (FVG)	공정가치 갭 (FVG)	Adil Değer Boşlukları (FVG)
Session Sweeps	Свипы сессий	Barridos de sesión	时段流动性扫单	세션 유동성 스윕	Seans Süpürmeleri
Layers	Слои	Capas	图层	레이어	Katmanlar
Opacity	Прозрачность	Opacidad	不透明度	불투명도	Opaklık
Labels	Метки	Etiquetas	标签	라벨	Etiketler
On	Вкл	Sí	开	켜짐	Açık
Macro Calendar Auto-Guard	Автозащита макрокалендаря	Auto-protección calendario macro	宏观日历自动保护	매크로 캘린더 자동 보호	Makro Takvim Otomatik Koruma
Pre-event (min)	До события (мин)	Antes del evento (min)	事件前（分钟）	이벤트 전(분)	Etkinlik öncesi (dk)
Post-event (min)	После события (мин)	Después del evento (min)	事件后（分钟）	이벤트 후(분)	Etkinlik sonrası (dk)
Impact	Важность	Impacto	影响等级	영향도	Etki
High only	Только высокая	Solo alto	仅高影响	높음만	Yalnızca yüksek
High + Medium	Высокая + Средняя	Alto + Medio	高 + 中影响	높음 + 보통	Yüksek + Orta
Halve size (0.5x)	Уполовинить размер (0.5x)	Reducir tamaño (0.5x)	仓位减半 (0.5x)	규모 절반 (0.5x)	Boyutu yarıla (0.5x)
Switch regime	Сменить режим	Cambiar régimen	切换策略状态	레짐 전환	Rejim değiştir
Target regime	Целевой режим	Régimen objetivo	目标状态	대상 레짐	Hedef rejim
Defensive	Защитный	Defensivo	防御型	방어형	Savunmacı
Breaker reset	Ограничитель сброшен	Interruptor restablecido	熔断已重置	서킷 브레이커 초기화됨	Devre kesici sıfırlandı
Reset failed	Не удалось сбросить	Error al restablecer	重置失败	초기화 실패	Sıfırlama başarısız
Portfolio drawdown	Просадка портфеля	Drawdown de cartera	组合回撤	포트폴리오 낙폭	Portföy düşüşü
Breaker tripped	Сработал стоп-кран	Interruptor activado	熔断已触发	브레이커 작동됨	Devre kesici tetiklendi
DD	Прос.	DD	回撤	낙폭	DD
Drawdown breaker tripped	Сработал ограничитель просадки	Interruptor de drawdown activado	回撤熔断已触发	낙폭 서킷 브레이커 작동됨	Düşüş devre kesicisi tetiklendi
Drawdown Circuit Breaker	Ограничитель просадки	Interruptor de drawdown	回撤熔断器	낙폭 서킷 브레이커	Düşüş Devre Kesicisi
Tripped	Сработал	Activado	已触发	작동됨	Tetiklendi
Eq	Кап	Cap	权益	자산	Varlık
Peak	Пик	Máx	峰值	고점	Zirve
Enable daily drawdown breaker	Включить дневной ограничитель просадки	Activar interruptor de drawdown diario	启用单日回撤熔断	일일 낙폭 서킷 브레이커 활성화	Günlük düşüş devre kesicisini etkinleştir
Max DD %	Макс DD %	DD máx %	最大回撤 %	최대 낙폭 %	Maks DD %
Max DD $	Макс DD $	DD máx $	最大回撤 $	최대 낙폭 $	Maks DD $
Daily loss $	Дневн. убыток $	Pérdida diaria $	单日亏损 $	일일 손실 $	Günlük kayıp $
On breach	При пробое	Al superar	触发动作	위반 시 조치	İhlal durumunda
Pause all tasks	Пауза всех задач	Pausar todas las tareas	暂停全部任务	모든 작업 일시 중지	Tüm görevleri duraklat
Halve sizing (0.5x)	Уполовинить объём (0.5x)	Reducir tamaño a la mitad (0.5x)	仓位减半 (0.5x)	규모 절반 축소 (0.5x)	Boyutlandırmayı yarıla (0.5x)
Flatten paper & pause	Закрыть Paper и пауза	Cerrar paper y pausar	平仓模拟并暂停	모의 포지션 청산 및 중지	Kağıdı kapat ve duraklat
Flatten all (reduce-only)	Закрыть всё (reduce-only)	Cerrar todo (solo reducir)	全平仓（仅减仓）	전체 청산(감축 전용)	Tümünü kapat (yalnızca azalt)
Include unrealized PnL	Учитывать нереализ. PnL	Incluir PnL no realizado	计入未实现盈亏	미실현 손익 포함	Gerçekleşmemiş K/Z dahil et
Walk-forward study failed	Ошибка walk-forward анализа	Error en estudio walk-forward	前推验证失败	워크포워드 분석 실패	Walk-forward çalışması başarısız
Monte Carlo stress test failed	Ошибка стресс-теста Монте-Карло	Error en prueba de estrés Monte Carlo	蒙特卡洛压力测试失败	몬테카를로 스트레스 테스트 실패	Monte Carlo stres testi başarısız
Walk-Forward	Walk-Forward	Walk-Forward	前推验证	워크포워드	Walk-Forward
Monte Carlo	Монте-Карло	Monte Carlo	蒙特卡洛	몬테카를로	Monte Carlo
Folds	Фолды	Pliegues	折数	폴드	Katmanlar
Train %	Обучение %	Entrenamiento %	训练占比 %	학습 비율 %	Eğitim %
Expanding	Расширяемое	Expansiva	扩展窗口	확장형	Genişleyen
Rolling	Скользящее	Móvil	滚动窗口	롤링형	Kayan
Calmar	Калмар	Calmar	卡玛比率	칼마	Calmar
Run Walk-Forward	Запустить Walk-Forward	Ejecutar Walk-Forward	运行前推验证	워크포워드 실행	Walk-Forward çalıştır
Apply params	Применить параметры	Aplicar parámetros	应用参数	파라미터 적용	Parametreleri uygula
Verdict	Вердикт	Veredicto	结论	판정	Karar
Stability	Стабильность	Estabilidad	稳定性	안정성	Kararlılık
OOS Efficiency	Эффект. OOS	Eficiencia OOS	样本外效率	OOS 효율성	OOS Verimliliği
Positive folds	Плюсовых фолдов	Pliegues positivos	正收益折数	수익 폴드 비율	Pozitif katmanlar
Stitched return	Сшитая доходность	Retorno unido	拼接收益	연결 수익률	Birleşik getiri
OOS Sharpe	OOS Шарп	Sharpe OOS	样本外夏普	OOS 샤프	OOS Sharpe
Stitched OOS equity	Сшитая кривая OOS	Curva de capital OOS	拼接样本外权益曲线	연결 OOS 자산 곡선	Birleşik OOS sermaye eğrisi
Fold	Фолд	Pliegue	折	폴드	Katman
OOS window	Окно OOS	Ventana OOS	样本外区间	OOS 구간	OOS aralığı
IS Sharpe	IS Шарп	Sharpe IS	样本内夏普	IS 샤프	IS Sharpe
OOS Return	OOS Доход	Retorno OOS	样本外收益	OOS 수익률	OOS Getiri
Params	Параметры	Parámetros	参数	파라미터	Parametreler
Iterations	Итерации	Iteraciones	迭代次数	반복 횟수	Yineleme
Resampling	Ресэмплинг	Remuestreo	重采样方法	리샘플링	Yeniden örnekleme
IID Bootstrap	IID бутстрэп	Bootstrap IID	独立同分布自助法	IID 부트스트랩	IID Bootstrap
Block Bootstrap	Блочный бутстрэп	Bootstrap por bloques	分块自助法	블록 부트스트랩	Blok Bootstrap
Trade Shuffle	Перемешивание сделок	Mezcla de operaciones	交易重排	거래 순서 셔플	İşlem Karıştırma
Block size	Размер блока	Tamaño de bloque	块大小	블록 크기	Blok boyutu
Ruin DD %	Разорение DD %	Ruina DD %	爆仓回撤 %	파산 낙폭 %	İflas DD %
Seed	Сид	Semilla	随机种子	시드	Tohum
Run Monte Carlo	Запустить Монте-Карло	Ejecutar Monte Carlo	运行蒙特卡洛	몬테카를로 실행	Monte Carlo çalıştır
Median return	Медиан. доход	Retorno mediano	中位收益	중앙 수익률	Medyan getiri
P5 tail	Хвост P5	Cola P5	P5 尾部	P5 하위	P5 kuyruk
Median DD	Медиан. DD	DD mediano	中位回撤	중앙 낙폭	Medyan DD
P95 DD	P95 DD	DD P95	P95 回撤	P95 낙폭	P95 DD
Profitable paths	Прибыльных путей	Rutas rentables	盈利路径占比	수익 경로 비율	Kârlı yollar
Prob. of ruin	Риск разорения	Prob. de ruina	破产概率	파산 확률	İflas olasılığı
Equity fan chart (P5–P95 / P25–P75 / P50)	Веер капитала (P5–P95 / P25–P75 / P50)	Abanico de capital (P5–P95 / P25–P75 / P50)	权益扇形图 (P5–P95 / P25–P75 / P50)	자산 팬 차트 (P5–P95 / P25–P75 / P50)	Sermaye yelpaze grafiği (P5–P95 / P25–P75 / P50)
Monte Carlo equity fan	Веер капитала Монте-Карло	Abanico de capital Monte Carlo	蒙特卡洛权益扇形图	몬테카를로 자산 팬 차트	Monte Carlo sermaye yelpazesi
Drawdown breach odds	Вероятность просадки	Probabilidad de drawdown	回撤触发概率	낙폭 돌파 확률	Düşüş eşiği olasılıkları
Return distribution	Распределение доходности	Distribución de retornos	收益分布	수익률 분포	Getiri dağılımı
Synced	Синхронизировано	Sincronizado	已同步	동기화됨	Senkronize edildi
On-chain orders up to date	Ончейн-ордера актуальны	Órdenes on-chain al día	链上订单已是最新	온체인 주문이 최신 상태입니다	Zincir üstü emirler güncel
Failed to sync triggers	Не удалось синхронизировать триггеры	Error al sincronizar disparadores	同步触发器失败	트리거 동기화 실패	Tetikleyiciler senkronize edilemedi
Max per tx	Макс. за транзакцию	Máx. por tx	单笔上限	건당 최대 한도	İşlem başı maks.
Min SOL reserve	Мин. резерв SOL	Reserva mín. de SOL	最低 SOL 储备	최소 SOL 예비금	Min. SOL rezervi
rungs	ступеней	niveles	档位	단계	kademe
Instant sell 100%	Мгновенно продать 100%	Venta instantánea 100%	立即卖出 100%	100% 즉시 매도	Anında %100 sat
Slip	Проск.	Desl.	滑点	슬리피지	Kayma
Slippage exceeds wallet cap	Проскальзывание превышает лимит кошелька	El deslizamiento supera el límite de la billetera	滑点超过钱包上限	슬리피지가 지갑 한도를 초과했습니다	Kayma cüzdan sınırını aşıyor
On-chain Solana PDA escrow	Ончейн PDA-эскроу Solana	Escrow PDA on-chain en Solana	Solana 链上 PDA 托管	온체인 Solana PDA 에스크로	Zincir üstü Solana PDA emaneti
Transfer Tax	Налог на перевод	Impuesto de transferencia	转账税	전송 수수료	Transfer Vergisi
Interval must be at least 15 seconds	Интервал должен быть не менее 15 секунд	El intervalo debe ser de al menos 15 segundos	间隔必须至少为 15 秒	간격은 최소 15초 이상이어야 합니다	Aralık en az 15 saniye olmalıdır
order	ордер	orden	笔	주문	emir
orders	ордеров	órdenes	笔订单	주문	emir
24 hours	24 часа	24 horas	24 小时	24시간	24 saat
7 days	7 дней	7 días	7 天	7일	7 gün
30 days	30 дней	30 días	30 天	30일	30 gün
Program	Программа	Programa	程序	프로그램	Program
Buys	Покупки	Compras	买入	매수	Alımlar
Sells	Продажи	Ventas	卖出	매도	Satışlar
No recent DEX swaps	Нет недавних DEX-свопов	Sin swaps DEX recientes	暂无近期 DEX 兑换	최근 DEX 스왑 없음	Son DEX takası yok
DEX Liquidity Pools	Пулы ликвидности DEX	Pools de liquidez DEX	DEX 流动性池	DEX 유동성 풀	DEX Likidite Havuzları
No DEX pools found	Пулы DEX не найдены	No se encontraron pools DEX	未找到 DEX 流动性池	DEX 풀을 찾을 수 없습니다	DEX havuzu bulunamadı
Security audit unavailable	Аудит безопасности недоступен	Auditoría de seguridad no disponible	安全审计暂不可用	보안 감사를 사용할 수 없습니다	Güvenlik denetimi kullanılamıyor
RPC & Usage	RPC и расход	RPC y uso	RPC 与用量	RPC 및 사용량	RPC ve Kullanım
Wallet RPCs	RPC кошельков	RPC de carteras	钱包 RPC	지갑 RPC	Cüzdan RPC'leri
Market & On-Chain APIs	Рыночные и ончейн API	APIs de mercado y on-chain	行情与链上 API	마켓 및 온체인 API	Piyasa ve Zincir Üstü API'ler
Storage & History	Хранилище и история	Almacenamiento e historial	存储与历史	저장소 및 히스토리	Depolama ve Geçmiş
Archive Size	Размер архива	Tamaño del archivo	归档大小	아카이브 크기	Arşiv Boyutu
Stored Bars	Сохранённые бары	Velas guardadas	已存 K 线	저장된 봉	Kayıtlı Mumlar
Series	Серии	Series	序列	시리즈	Seri
Watchlist Sync	Синхр. списка	Sinc. lista	自选同步	관심목록 동기화	İzleme Listesi Eşitleme
Include 1m	Включать 1m	Incluir 1m	包含 1m	1m 포함	1dk dahil et
Sync Watchlists	Синхр. списки	Sincronizar listas	同步自选	관심목록 동기화	Listeleri Eşitle
Scan Gaps	Поиск пропусков	Buscar huecos	扫描缺口	누락 구간 스캔	Boşlukları Tara
Repair Missing	Восстановить	Reparar faltantes	修复缺失	누락 복구	Eksikleri Onar
Repairing…	Восстановление…	Reparando…	修复中…	복구 중…	Onarılıyor…
Download ZIP	Скачать ZIP	Descargar ZIP	下载 ZIP	ZIP 다운로드	ZIP İndir
Upload History	Загрузить историю	Subir historial	上传历史	히스토리 업로드	Geçmiş Yükle
Restore Defaults	Сбросить по умолч.	Restaurar valores	恢复默认	기본값 복원	Varsayılanları Yükle
Default feeds restored	Потоки по умолчанию восстановлены	Fuentes predeterminadas restauradas	已恢复默认数据源	기본 피드가 복원되었습니다	Varsayılan akışlar geri yüklendi
Could not restore defaults	Не удалось восстановить потоки	No se pudieron restaurar los valores	无法恢复默认设置	기본값을 복원할 수 없습니다	Varsayılanlar geri yüklenemedi
Data Health	Состояние данных	Estado de datos	数据状态	데이터 상태	Veri Durumu
Oldest event	Возраст событий	Evento más antiguo	最早事件	가장 오래된 이벤트	En eski olay
Weight	Вес	Peso	权重	가중치	Ağırlık
Gaps	Пропуски	Huecos	缺口	누락	Boşluklar
Reconnects	Переподключения	Reconexiones	重连	재연결	Yeniden bağlantı
Cooldown	Пауза	Espera	冷却	대기	Bekleme
Errors / Limits	Ошибки / лимиты	Errores / límites	错误 / 限流	오류 / 제한	Hata / Sınır
Avg Latency	Ср. задержка	Latencia prom.	平均延迟	평균 지연시간	Ort. Gecikme
Repair Gaps	Восстановить пропуски	Reparar huecos	修复缺口	누락 복구	Boşlukları Onar
Coverage (UTC)	Охват (UTC)	Cobertura (UTC)	时间范围 (UTC)	범위 (UTC)	Kapsam (UTC)
Integrity	Целостность	Integridad	完整性	무결성	Bütünlük
Clean	Ок	Limpio	完整	정상	Temiz
Repair	Починить	Reparar	修复	복구	Onar
Repaired	Восстановлено	Reparado	已修复	복구됨	Onarıldı
No gaps detected	Пропусков не найдено	No se detectaron huecos	未检测到缺口	누락 구간이 없습니다	Boşluk tespit edilmedi
No missing bars to fill	Нет пропущенных баров	No faltan velas por completar	无缺失 K 线需要补齐	채울 누락 봉이 없습니다	Doldurulacak eksik mum yok
Gap scan failed	Ошибка сканирования пропусков	Error al buscar huecos	缺口扫描失败	누락 스캔 실패	Boşluk taraması başarısız
Gap repair failed	Ошибка восстановления пропусков	Error al reparar huecos	缺口修复失败	누락 복구 실패	Boşluk onarımı başarısız
Export failed	Ошибка экспорта	Error al exportar	导出失败	내보내기 실패	Dışa aktarma başarısız
Downloaded	Скачано	Descargado	已下载	다운로드됨	İndirildi
Failed to load storage status	Не удалось загрузить статус хранилища	Error al cargar el almacenamiento	无法加载存储状态	저장소 상태를 불러오지 못했습니다	Depolama durumu yüklenemedi
symbols for sync	символов в очереди	símbolos para sincronizar	个待同步标的	개 심볼 동기화 대기	sembol eşitlemeye alındı
Watchlist sync up to date	Списки наблюдения актуальны	Listas de seguimiento al día	自选列表已是最新	관심목록 동기화가 최신 상태입니다	İzleme listesi güncel
gaps found	пропусков найдено	huecos hallados	处缺口	개 누락	boşluk bulundu
missing bars	пропущенных баров	velas faltantes	根缺失 K 线	개 누락 봉	eksik mum
gaps	пропусков	huecos	处缺口	개 구간	boşluk
series	серий	series	个序列	개 시리즈	seri
Solana & On-Chain Quotas	Квоты Solana и ончейн	Cuotas de Solana y on-chain	Solana 与链上限额	Solana 및 온체인 할당량	Solana ve Zincir Üstü Kotalar
Macro & News Quotas	Квоты макро и новостей	Cuotas de macro y noticias	宏观与新闻限额	매크로 및 뉴스 할당량	Makro ve Haber Kotaları
Merge mode	Режим слияния	Modo de fusión	合并模式	병합 모드	Birleştirme modu
Fill missing only (keep existing)	Только пропуски (сохранить текущие)	Solo rellenar faltantes (mantener existentes)	仅补齐缺失（保留现有数据）	누락만 채우기 (기존 유지)	Yalnızca eksikleri doldur (mevcutları koru)
Overwrite overlapping bars	Перезаписать совпадающие бары	Sobrescribir velas superpuestas	覆盖重叠 K 线	겹치는 봉 덮어쓰기	Çakışan mumların üzerine yaz
Geo-blocked from this region (HTTP 451)	Геоблокировка в этом регионе (HTTP 451)	Bloqueo regional en esta ubicación (HTTP 451)	当前地区受地域限制 (HTTP 451)	이 지역에서 차단됨 (HTTP 451)	Bu bölgede coğrafi kısıtlama (HTTP 451)
Rate-limited (HTTP 429) — backing off	Превышен лимит запросов (HTTP 429) — пауза	Límite de tasa alcanzado (HTTP 429) — pausando	触发限流 (HTTP 429) — 退避重试中	요청 한도 초과 (HTTP 429) — 대기 중	Hız limiti (HTTP 429) — bekleniyor
Formats: CSV (Standard / Exchange / Yahoo), JSON, or NDJSON	Форматы: CSV (Стандарт / Биржа / Yahoo), JSON или NDJSON	Formatos: CSV (Estándar / Exchange / Yahoo), JSON o NDJSON	格式：CSV（标准 / 交易所 / Yahoo）、JSON 或 NDJSON	형식: CSV (표준 / 거래소 / Yahoo), JSON 또는 NDJSON	Biçimler: CSV (Standart / Borsa / Yahoo), JSON veya NDJSON
No cached historical series yet. Start feeds, sync Watchlists, or upload CSV / JSON history into any exchange.	Кэшированных исторических серий пока нет. Запустите потоки, синхронизируйте списки или загрузите CSV / JSON для любой биржи.	Aún no hay series históricas guardadas. Inicia las fuentes, sincroniza listas o sube historial CSV / JSON en cualquier exchange.	暂无本地历史 K 线序列。请启动数据源、同步自选列表，或向任意交易所上传 CSV / JSON 历史数据。	아직 저장된 과거 시계열이 없습니다. 피드를 시작하거나 관심목록을 동기화하거나 거래소에 CSV / JSON 히스토리를 업로드하세요.	Henüz önbelleğe alınmış geçmiş seri yok. Akışları başlatın, izleme listelerini eşitleyin veya herhangi bir borsaya CSV / JSON geçmişi yükleyin.
Testnet only	Только Testnet	Solo Testnet	仅测试网	테스트넷만	Yalnızca Testnet
Show Mainnet	Показать Mainnet	Mostrar Mainnet	显示主网	메인넷 표시	Mainnet Göster
Filter	Фильтр	Filtro	筛选	필터	Filtre
Public / Custom	Публичный / Свой	Público / Propio	公共 / 自定义	공용 / 사용자 지정	Genel / Özel
Helius	Helius	Helius	Helius	Helius	Helius
Spend & Limits	Расходы и лимиты	Gasto y límites	支出与限额	지출 및 한도	Harcama ve Limitler
Execution Wallets	Кошельки исполнения	Carteras de ejecución	交易执行钱包	실행 지갑	İşlem Cüzdanları
Manage in Wallets	Открыть в Кошельках	Gestionar en Carteras	在钱包中管理	지갑에서 관리	Cüzdanlarda Yönet
Managed in Wallets	Управляется в Кошельках	Gestionado en Carteras	在钱包中管理	지갑에서 관리됨	Cüzdanlarda Yönetilir
Usage & Limits	Использование и лимиты	Uso y límites	用量与限额	사용량 및 한도	Kullanım ve Limitler
News & Macro Usage	Использование новостей и макро	Uso de noticias y macro	新闻与宏观用量	뉴스 및 매크로 사용량	Haber ve Makro Kullanımı
Live News Fetch & Health	Состояние потоков новостей	Estado de fuentes de noticias	实时新闻抓取与健康状态	실시간 뉴스 수집 및 상태	Canlı Haber Akışı ve Sağlık
Sync now	Синхронизировать	Sincronizar ahora	立即同步	지금 동기화	Şimdi Eşitle
Cooling / Errors	Пауза / Ошибки	En pausa / Errores	冷却 / 错误	대기 / 오류	Bekleme / Hatalar
Items / Median Lag	Записи / Задержка	Elementos / Latencia	条目 / 中位延迟	항목 / 중앙 지연	Öğe / Medyan Gecikme
New rounds paused while active claims and rent reclaim finish.	Новые раунды приостановлены до завершения выплат и возврата ренты.	Nuevas rondas en pausa mientras terminan los reclamos y el retorno de renta.	新轮次已暂停，等待待领取奖励和租金回收完成。	보상 청구와 렌트 회수가 완료될 때까지 새 라운드가 일시 중지됩니다.	Aktif talepler ve kira iadesi tamamlanırken yeni turlar duraklatıldı.
Drain	Вывести	Drenar	排空	정리	Boşalt
Expand chart data	Развернуть данные графика	Expandir datos del gráfico	展开图表数据	차트 데이터 펼치기	Grafik verilerini genişlet
Collapse chart data	Свернуть данные графика	Contraer datos del gráfico	收起图表数据	차트 데이터 접기	Grafik verilerini daralt
Link	Связь	Enlace	联动	연결	Bağlantı
Show workspace bar	Показать панель рабочих пространств	Mostrar barra de espacios	显示工作区栏	워크스페이스 바 표시	Çalışma alanı çubuğunu göster
Reset back to a single clean Workspace 1	Сбросить до одного чистого Workspace 1	Restablecer a un único Workspace 1 limpio	重置为单个干净的 Workspace 1	단일 초기 Workspace 1로 초기화	Tek bir temiz Workspace 1 durumuna sıfırla
Reset all	Сбросить всё	Restablecer todo	全部重置	모두 초기화	Tümünü sıfırla
Double-click to rename	Двойной клик для переименования	Doble clic para renombrar	双击重命名	더블클릭하여 이름 변경	Yeniden adlandırmak için çift tıklayın
Hide workspace bar	Скрыть панель рабочих пространств	Ocultar barra de espacios	隐藏工作区栏	워크스페이스 바 숨기기	Çalışma alanı çubuğunu gizle
Terminal settings	Настройки терминала	Ajustes del terminal	终端设置	터미널 설정	Terminal ayarları
News & macro markers	Маркеры новостей и макро	Marcadores de noticias y macro	新闻与宏观标记	뉴스 및 매크로 마커	Haber ve makro işaretleri
Reset all workspaces	Сбросить все рабочие пространства	Restablecer todos los espacios	重置所有工作区	모든 워크스페이스 초기화	Tüm çalışma alanlarını sıfırla
Channels	Каналы	Canales	频道	채널	Kanallar
Stop Data	Остановить данные	Detener datos	停止数据	데이터 중지	Veriyi Durdur
Start Data	Запустить данные	Iniciar datos	启动数据	데이터 시작	Veriyi Başlat
Trader + News	Трейдер + Новости	Trader + Noticias	交易 + 新闻	트레이더 + 뉴스	Trader + Haberler
Miner + Markets	Майнер + Рынки	Minero + Mercados	矿工 + 市场	마이너 + 마켓	Madenci + Piyasalar
Wallets, WEN Mining, Trading, Tasks & News command center	Командный центр: кошельки, WEN Mining, торговля, задачи и новости	Centro de mando: carteras, WEN Mining, trading, tareas y noticias	钱包、WEN 挖矿、交易、任务与新闻指挥中心	지갑, WEN 마이닝, 트레이딩, 작업 및 뉴스 커맨드 센터	Cüzdanlar, WEN Madenciliği, İşlem, Görevler ve Haberler komuta merkezi
Live Chart, Positions, Wire, Calendar & Order Ticket	Живой график, позиции, лента, календарь и ордерный тикет	Gráfico en vivo, posiciones, noticias, calendario y ticket de orden	实时图表、持仓、快讯、日历与下单面板	실시간 차트, 포지션, 속보, 캘린더 및 주문 티켓	Canlı Grafik, Pozisyonlar, Haber Akışı, Takvim ve Emir Bileti
WEN Mining, Wallets, Tasks, Chart, Heatmap, Watchlist & TV	WEN Mining, кошельки, задачи, график, тепловая карта, список и ТВ	WEN Mining, carteras, tareas, gráfico, mapa de calor, lista y TV	WEN 挖矿、钱包、任务、图表、热力图、自选与直播电视	WEN 마이닝, 지갑, 작업, 차트, 히트맵, 관심종목 및 TV	WEN Madenciliği, Cüzdanlar, Görevler, Grafik, Isı Haritası, İzleme Listesi ve TV
Starter Chart, Watchlist, Tasks & AI Copilot workspace	Стартовая панель: график, список наблюдения, задачи и AI Copilot	Espacio inicial: gráfico, lista de seguimiento, tareas y AI Copilot	初始布局：图表、自选列表、任务与 AI 副驾驶	스타터 차트, 관심종목, 작업 및 AI 코파일럿 워크스페이스	Başlangıç Grafik, İzleme Listesi, Görevler ve AI Copilot çalışma alanı
Classic	Классический	Clásico	经典	클래식	Klasik
Pro Depth	Про глубина	Profundidad Pro	专业深度	프로 뎁스	Pro Derinlik
Staker + Portfolio	Стейкер + Портфель	Staker + Portafolio	质押 + 组合	스테이커 + 포트폴리오	Staker + Portföy
Mine Composer	Панель майнинга	Compositor de minería	挖矿面板	마이닝 컴포저	Madencilik Paneli
Records	Записи	Registros	记录	기록	Kayıtlar
Depth & Rounds	Глубина и раунды	Profundidad y rondas	深度与轮次	뎁스 및 라운드	Derinlik ve Turlar
BTC Chart, Records dock & sticky Mine Composer	График BTC, док записей и закреплённая панель майнинга	Gráfico BTC, panel de registros y compositor de minería fijo	BTC 图表、记录栏与固定挖矿面板	BTC 차트, 기록 도크 및 고정 마이닝 컴포저	BTC Grafiği, Kayıtlar ve sabit Madencilik Paneli
Chart, Records, A-E Depth & Rounds + Mine Composer	График, записи, глубина A-E и раунды + панель майнинга	Gráfico, registros, profundidad A-E y rondas + compositor	图表、记录、A-E 深度与轮次 + 挖矿面板	차트, 기록, A-E 뎁스 및 라운드 + 마이닝 컴포저	Grafik, Kayıtlar, A-E Derinlik ve Turlar + Madencilik Paneli
Chart, WENSAT/FCOD Stake, Portfolio & Mine Composer	График, стейкинг WENSAT/FCOD, портфель и панель майнинга	Gráfico, staking WENSAT/FCOD, portafolio y compositor	图表、WENSAT/FCOD 质押、组合与挖矿面板	차트, WENSAT/FCOD 스테이킹, 포트폴리오 및 마이닝 컴포저	Grafik, WENSAT/FCOD Stake, Portföy ve Madencilik Paneli
Chart, Journal, Assets, Depth & Mine Composer	График, журнал, активы, глубина и панель майнинга	Gráfico, diario, activos, profundidad y compositor	图表、日志、资产、深度与挖矿面板	차트, 저널, 자산, 뎁스 및 마이닝 컴포저	Grafik, Günlük, Varlıklar, Derinlik ve Madencilik Paneli
WEN Chart	График WEN	Gráfico WEN	WEN 图表	WEN 차트	WEN Grafik
WEN Stake	Стейкинг WEN	Staking WEN	WEN 质押	WEN 스테이크	WEN Stake
WEN Portfolio	Портфель WEN	Portafolio WEN	WEN 组合	WEN 포트폴리오	WEN Portföy
WEN Port	Портф. WEN	Port. WEN	WEN 组合	WEN 포트	WEN Portf.
WEN Journal	Журнал WEN	Diario WEN	WEN 日志	WEN 저널	WEN Günlük
WEN Jrnl	Журн. WEN	Diar. WEN	WEN 日志	WEN 저널	WEN Günl.
WEN Chart, Mine Composer, Depth, Wallets & Heatmap	График WEN, панель майнинга, глубина, кошельки и тепловая карта	Gráfico WEN, compositor, profundidad, carteras y mapa de calor	WEN 图表、挖矿面板、深度、钱包与热力图	WEN 차트, 마이닝 컴포저, 뎁스, 지갑 및 히트맵	WEN Grafik, Madencilik Paneli, Derinlik, Cüzdanlar ve Isı Haritası
Confirm mining action	Подтвердите действие майнинга	Confirmar acción de minería	确认挖矿操作	마이닝 작업 확인	Madencilik işlemini onayla
Chart settings	Настройки графика	Ajustes del gráfico	图表设置	차트 설정	Grafik ayarları
Chart settings…	Настройки графика…	Ajustes del gráfico…	图表设置…	차트 설정…	Grafik ayarları…
Recording 24/7 — open chart data settings	Запись 24/7 — открыть настройки данных графика	Grabando 24/7 — abrir ajustes de datos del gráfico	24/7 录制中 — 打开图表数据设置	24/7 녹화 중 — 차트 데이터 설정 열기	7/24 Kaydediliyor — grafik veri ayarlarını aç
Countdown to bar close	Обратный отсчёт до закрытия свечи	Cuenta regresiva al cierre de vela	K 线收盘倒计时	봉 마감 카운트다운	Mum kapanış geri sayımı
Quick alert or order at price	Быстрый алерт или ордер по цене	Alerta rápida u orden en precio	在此价格快速添加提醒或挂单	해당 가격에 빠른 알림 또는 주문	Fiyatta hızlı alarm veya emir
Add alert	Добавить алерт	Añadir alerta	添加提醒	알림 추가	Alarm ekle
Auto scale & reset view	Автомасштаб и сброс вида	Escala automática y restablecer vista	自动缩放并重置视图	자동 스케일 및 보기 초기화	Otomatik ölçek ve görünümü sıfırla
Status line	Строка статуса	Línea de estado	状态栏	상태 표시줄	Durum satırı
Scales & lines	Шкалы и линии	Escalas y líneas	坐标轴与线条	스케일 및 라인	Ölçekler ve çizgiler
Canvas	Холст	Lienzo	画布	캔버스	Tuval
Events & Data	События и данные	Eventos y datos	事件与数据	이벤트 및 데이터	Olaylar ve Veriler
Style preset	Пресет стиля	Estilo predefinido	样式预设	스타일 프리셋	Stil ön ayarı
Fased Default	Fased по умолчанию	Fased predeterminado	Fased 默认	Fased 기본값	Fased Varsayılan
Clean Minimal	Чистый минимализм	Minimalista limpio	简洁无网格	클린 미니멀	Sade Minimal
Monochrome Pro	Монохром Про	Monocromo Pro	单色专业版	모노크롬 프로	Monokrom Pro
High Contrast	Высокий контраст	Alto contraste	高对比度	고대비	Yüksek Kontrast
Apply defaults	Применить по умолчанию	Aplicar valores predeterminados	恢复默认设置	기본값 적용	Varsayılanları uygula
Watermark	Водяной знак	Marca de agua	水印	워터마크	Filigran
Corner brand	Логотип в углу	Marca en esquina	角落品牌	코너 브랜드	Köşe logosu
Symbol & TF	Тикер и ТФ	Símbolo y TF	标的与周期	심볼 및 주기	Sembol ve ZD
Brand + Symbol	Бренд + Тикер	Marca + Símbolo	品牌 + 标的	브랜드 + 심볼	Marka + Sembol
Replay only	Только в реплее	Solo en repetición	仅回放模式	리플레이 전용	Yalnızca tekrar
Session breaks	Разделители сессий	Separadores de sesión	交易时段分隔线	세션 구분선	Seans ayrımları
menu	меню	menú	菜单	메뉴	menü
Zoom Box	Область зума	Área de zoom	框选缩放	영역 확대	Alan Yakınlaştır
Strong Magnet	Сильный магнит	Imán fuerte	强磁吸	강한 자석	Güçlü Mıknatıs
Weak Magnet	Слабый магнит	Imán suave	弱磁吸	약한 자석	Zayıf Mıknatıs
Magnet mode	Режим магнита	Modo de imán	磁吸模式	자석 모드	Mıknatıs modu
Hide options	Параметры скрытия	Opciones de ocultar	隐藏选项	숨기기 옵션	Gizleme seçenekleri
Clear options	Параметры очистки	Opciones de limpiar	清除选项	지우기 옵션	Temizleme seçenekleri
Favorites toolbar	Панель избранного	Barra de favoritos	收藏工具栏	즐겨찾기 도구 모음	Favoriler araç çubuğu
Move favorites toolbar	Переместить панель избранного	Mover barra de favoritos	移动收藏工具栏	즐겨찾기 도구 모음 이동	Favoriler araç çubuğunu taşı
Remove from favorites	Убрать из избранного	Quitar de favoritos	取消收藏	즐겨찾기에서 제거	Favorilerden çıkar
Add to favorites	Добавить в избранное	Añadir a favoritos	添加到收藏	즐겨찾기에 추가	Favorilere ekle
Hide indicators	Скрыть индикаторы	Ocultar indicadores	隐藏指标	지표 숨기기	Göstergeleri gizle
Hide positions & orders	Скрыть позиции и ордера	Ocultar posiciones y órdenes	隐藏持仓和委托	포지션 및 주문 숨기기	Pozisyonları ve emirleri gizle
Show all	Показать всё	Mostrar todo	全部显示	모두 표시	Tümünü göster
Hide all	Скрыть всё	Ocultar todo	全部隐藏	모두 숨기기	Tümünü gizle
Remove drawings	Удалить рисунки	Eliminar dibujos	删除绘图	드로잉 제거	Çizimleri kaldır
Remove indicators	Удалить индикаторы	Eliminar indicadores	删除指标	지표 제거	Göstergeleri kaldır
Remove drawings & indicators	Удалить рисунки и индикаторы	Eliminar dibujos e indicadores	删除绘图与指标	드로잉 및 지표 제거	Çizimleri ve göstergeleri kaldır
Trading Stamp	Торговый штамп	Sello de trading	交易标记	트레이딩 스탬프	İşlem Damgası
Drag area to zoom · Esc	Выделите область для зума · Esc	Arrastra el área para hacer zoom · Esc	拖拽框选区域缩放 · Esc	영역을 드래그하여 확대 · Esc	Yakınlaştırmak için alan sürükleyin · Esc
Click or drag to measure · Esc	Кликните или потяните для замера · Esc	Haz clic o arrastra para medir · Esc	点击或拖拽测量 · Esc	클릭하거나 드래그하여 측정 · Esc	Ölçmek için tıklayın veya sürükleyin · Esc
Click any drawing to delete · Esc	Кликните по рисунку для удаления · Esc	Haz clic en un dibujo para eliminarlo · Esc	点击任意绘图删除 · Esc	삭제할 드로잉을 클릭하세요 · Esc	Silmek için herhangi bir çizime tıklayın · Esc
Click chart to place · Esc	Кликните по графику для размещения · Esc	Haz clic en el gráfico para colocar · Esc	点击图表放置 · Esc	차트를 클릭하여 배치 · Esc	Yerleştirmek için grafiğe tıklayın · Esc
Hold & drag to draw · Esc	Удерживайте и тяните для рисования · Esc	Mantén y arrastra para dibujar · Esc	按住并拖拽绘制 · Esc	길게 눌러 드래그하여 그리기 · Esc	Çizmek için basılı tutup sürükleyin · Esc
Click next point · Double-click or Enter to finish	Кликните следующую точку · Двойной клик или Enter для завершения	Haz clic en el siguiente punto · Doble clic o Enter para finalizar	点击下一点 · 双击或按 Enter 完成	다음 지점 클릭 · 더블클릭 또는 Enter로 완료	Sonraki noktaya tıklayın · Bitirmek için çift tıklayın veya Enter
Click points to build path · Esc	Кликайте точки для построения пути · Esc	Haz clic en puntos para trazar la ruta · Esc	点击各点绘制路径 · Esc	지점을 클릭하여 경로 생성 · Esc	Yol oluşturmak için noktalara tıklayın · Esc
Click point	Укажите точку	Haz clic en el punto	点击锚点	지점 클릭	Noktaya tıklayın
Click third point · Esc	Кликните третью точку · Esc	Haz clic en el tercer punto · Esc	点击第三个锚点 · Esc	세 번째 지점 클릭 · Esc	Üçüncü noktaya tıklayın · Esc
Click second point · Esc	Кликните вторую точку · Esc	Haz clic en el segundo punto · Esc	点击第二个锚点 · Esc	두 번째 지점 클릭 · Esc	İkinci noktaya tıklayın · Esc
Click or drag baseline · Esc	Кликните или протяните базовую линию · Esc	Haz clic o arrastra la línea base · Esc	点击或拖拽基准线 · Esc	기준선을 클릭하거나 드래그 · Esc	Taban çizgisi için tıklayın veya sürükleyin · Esc
Click end point · Esc	Кликните конечную точку · Esc	Haz clic en el punto final · Esc	点击终点 · Esc	끝점 클릭 · Esc	Bitiş noktasına tıklayın · Esc
Click or drag start → end · Esc	Кликните или протяните начало → конец · Esc	Haz clic o arrastra inicio → fin · Esc	点击或拖拽起点 → 终点 · Esc	시작 → 끝을 클릭하거나 드래그 · Esc	Başlangıç → bitiş için tıklayın veya sürükleyin · Esc
AI Copilot — select chart range	AI-копилот — выбрать диапазон графика	Copiloto IA — seleccionar rango del gráfico	AI 助手 — 选择图表区间	AI 코파일럿 — 차트 구간 선택	AI Yardımcı — grafik aralığı seç
Explain this price move	Объяснить это движение цены	Explicar este movimiento de precio	解释此段价格波动	이 가격 움직임 설명	Bu fiyat hareketini açıkla
Find events behind this move	Найти события за этим движением	Buscar eventos detrás de este movimiento	查找引发此波动的事件	이 움직임의 배경 이벤트 찾기	Bu hareketin arkasındaki olayları bul
Analyze technicals in this area	Разобрать технику в этой зоне	Analizar los técnicos en esta zona	分析此区域的技术指标	이 구간 기술적 분석	Bu alandaki teknikleri analiz et
Ask about this range...	Спросить об этом диапазоне...	Preguntar sobre este rango...	询问此区间...	이 구간에 대해 질문...	Bu aralık hakkında sor...
Chart range	Диапазон графика	Rango del gráfico	图表区间	차트 구간	Grafik aralığı
Timezone — open chart settings	Часовой пояс — открыть настройки графика	Zona horaria — abrir ajustes del gráfico	时区 — 打开图表设置	시간대 — 차트 설정 열기	Saat dilimi — grafik ayarlarını aç
Dock beside Trade	Закрепить рядом с Trade	Acoplar junto a Trade	停靠在 Trade 旁	Trade 옆에 고정	Trade yanına sabitle
Clear range	Сбросить диапазон	Limpiar rango	清除区间	구간 지우기	Aralığı temizle
Select range	Выбрать диапазон	Seleccionar rango	选择区间	구간 선택	Aralık seç
Connect an AI provider	Подключите AI-провайдера	Conecta un proveedor de IA	连接 AI 提供商	AI 제공자 연결	Bir AI sağlayıcısı bağla
Connect an AI provider in Data & APIs first	Сначала подключите AI-провайдера в Data & APIs	Primero conecta un proveedor de IA en Datos y APIs	请先在数据与 API 中连接 AI 提供商	먼저 데이터 및 API에서 AI 제공자를 연결하세요	Önce Veri ve API'ler bölümünden bir AI sağlayıcısı bağlayın
Ask anything about the highlighted chart range:	Спросите что угодно о выделенном диапазоне графика:	Pregunta cualquier cosa sobre el rango resaltado del gráfico:	关于高亮图表区间可任意提问：	강조된 차트 구간에 대해 무엇이든 질문하세요:	Seçili grafik aralığı hakkında istediğiniz her şeyi sorun:
Highlight a range on the chart or ask about active indicators, layers, and news:	Выделите диапазон на графике или спросите об активных индикаторах, слоях и новостях:	Resalta un rango en el gráfico o pregunta por indicadores, capas y noticias activas:	在图表上高亮选择区间，或询问当前启用的指标、图层和新闻：	차트에서 구간을 선택하거나 활성 지표, 레이어, 뉴스에 대해 질문하세요:	Grafikte bir aralık seçin veya aktif göstergeler, katmanlar ve haberler hakkında sorun:
Link an AI provider in Data & APIs to analyze selected chart ranges, active indicators, strategies, and news catalysts.	Подключите AI-провайдера в Data & APIs для анализа выбранных диапазонов, активных индикаторов, стратегий и новостных катализаторов.	Vincula un proveedor de IA en Datos y APIs para analizar rangos seleccionados, indicadores activos, estrategias y catalizadores de noticias.	在数据与 API 中关联 AI 提供商，即可分析所选图表区间、启用指标、策略和新闻催化事件。	데이터 및 API에서 AI 제공자를 연결해 선택한 차트 구간, 활성 지표, 전략 및 뉴스 이벤트를 분석하세요.	Seçili grafik aralıklarını, aktif göstergeleri, stratejileri ve haber katalizörlerini analiz etmek için Veri ve API'ler bölümünden bir AI sağlayıcısı bağlayın.
Selected range, active indicators, layers, news & positions are injected automatically	Выбранный диапазон, активные индикаторы, слои, новости и позиции передаются автоматически	El rango seleccionado, indicadores activos, capas, noticias y posiciones se inyectan automáticamente	所选区间、启用指标、图层、新闻与持仓数据将自动注入上下文	선택 구간, 활성 지표, 레이어, 뉴스 및 포지션 정보가 자동으로 주입됩니다	Seçili aralık, aktif göstergeler, katmanlar, haberler ve pozisyonlar otomatik olarak eklenir
Snapshot & share	Снимок и экспорт	Captura y compartir	截图与分享	스냅샷 및 공유	Anlık görüntü ve paylaşım
Copy image	Копировать изображение	Copiar imagen	复制图片	이미지 복사	Görüntüyü kopyala
Save to Journal Idea	Сохранить в идеи журнала	Guardar en Ideas del Diario	保存到交易日志想法	저널 아이디어에 저장	Günlük Fikrine Kaydet
Hide positions / PnL	Скрыть позиции / PnL	Ocultar posiciones / PnL	隐藏持仓与盈亏	포지션 / 손익 숨기기	Pozisyonları / PnL'yi gizle
Brand signature bar	Фирменная подпись Fased	Barra de firma Fased	品牌签名底栏	브랜드 서명 바	Marka imza çubuğu
Show header strip	Показать верхнюю полосу	Mostrar barra superior	显示顶部信息栏	상단 헤더 바 표시	Üst bilgi şeridini göster
Chart snapshot copied	Снимок графика скопирован	Captura del gráfico copiada	图表截图已复制	차트 스냅샷 복사됨	Grafik görüntüsü kopyalandı
Unable to capture chart snapshot	Не удалось создать снимок графика	No se pudo capturar el gráfico	无法生成图表截图	차트 스냅샷을 캡처할 수 없습니다	Grafik görüntüsü alınamadı
Core offline — cannot save Journal Idea	Ядро офлайн — не удалось сохранить идею	Núcleo desconectado — no se puede guardar la idea	核心离线 — 无法保存日志想法	코어 오프라인 — 저널 아이디어를 저장할 수 없습니다	Çekirdek çevrimdışı — Günlük Fikri kaydedilemiyor
Saved to Journal Ideas	Сохранено в идеи журнала	Guardado en Ideas del Diario	已保存到交易日志想法	저널 아이디어에 저장됨	Günlük Fikirlerine kaydedildi
Unable to save Journal Idea	Не удалось сохранить идею в журнал	No se pudo guardar la idea en el diario	无法保存交易日志想法	저널 아이디어를 저장할 수 없습니다	Günlük Fikri kaydedilemedi
Preview chart snapshot	Просмотр снимка графика	Vista previa de captura del gráfico	预览图表截图	차트 스냅샷 미리보기	Grafik görüntüsünü önizle
Options Levels	Уровни опционов	Niveles de opciones	期权关键位	옵션 레벨	Opsiyon Seviyeleri
Move SL to breakeven	Перевести SL в безубыток	Mover SL a punto de equilibrio	将止损移至保本价	손절을 본절가로 이동	SL'yi başabaş noktasına taşı
Cancel order	Отменить ордер	Cancelar orden	取消委托	주문 취소	Emri iptal et
Auto-reveal, auto-claim & optional Vault sweep within round caps	Авто-раскрытие, авто-клейм и перевод в хранилище в пределах лимита	Auto-revelado, auto-reclamo y barrido opcional a bóveda dentro de límites	在每轮限额内自动揭示、自动领取并可选归集至金库	라운드 한도 내 자동 공개, 자동 청구 및 볼트 스윕	Tur limitleri dahilinde otomatik açma, talep ve isteğe bağlı kasa aktarımı
Autonomous AI & Tasks swaps under caps · External transfers off	Автономные свопы ИИ и задач в пределах лимитов · Внешние переводы выкл.	Swaps autónomos de IA y tareas bajo límites · Transferencias externas desactivadas	限额内的自主 AI 与任务兑换 · 外部转账关闭	한도 내 자율 AI 및 작업 스왑 · 외부 전송 꺼짐	Limitler dahilinde otonom YZ ve görev takasları · Dış transferler kapalı
Cold storage · Manual owner approval for every withdrawal	Холодное хранение · Ручное подтверждение владельца для каждого вывода	Almacenamiento frío · Aprobación manual del propietario para cada retiro	冷存储 · 每笔提现均需所有者手动确认	콜드 스토리지 · 모든 출금에 소유자 수동 승인 필요	Soğuk depolama · Her çekim için manuel sahip onayı
Ready for AI & Bots?	Готово для ИИ и ботов?	¿Listo para IA y bots?	准备好用于 AI 与机器人了吗？	AI 및 봇에 사용할 준비가 되셨나요?	YZ ve Botlar için hazır mı?
AI & Automation	ИИ и автоматизация	IA y automatización	AI 与自动化	AI 및 자동화	YZ ve Otomasyon
Activate for AI & Bots	Активировать для ИИ и ботов	Activar para IA y bots	为 AI 与机器人启用	AI 및 봇용 활성화	YZ ve Botlar için etkinleştir
Allow Tasks & Bots	Разрешить задачи и ботов	Permitir tareas y bots	允许任务与机器人	작업 및 봇 허용	Görevlere ve Botlara izin ver
Swaps & orders only	Только свопы и ордера	Solo swaps y órdenes	仅限兑换与订单	스왑 및 주문만	Yalnızca takaslar ve emirler
Swaps, DeFi & transfers	Свопы, DeFi и переводы	Swaps, DeFi y transferencias	兑换、DeFi 与转账	스왑, DeFi 및 전송	Takaslar, DeFi ve transferler
Allow instant swaps, limit/trigger, and recurring DCA orders	Разрешить мгновенные свопы, лимитные/триггерные и регулярные DCA-ордера	Permitir swaps instantáneos, órdenes límite/disparo y DCA recurrentes	允许即时兑换、限价/触发及定期定投订单	즉시 스왑, 지정가/트리거 및 정기 DCA 주문 허용	Anlık takaslara, limit/tetik ve yinelenen DCA emirlerine izin ver
Mainnet Signing (Global)	Подпись в Mainnet (глобально)	Firma en Mainnet (global)	主网签名（全局）	메인넷 서명 (전역)	Mainnet İmzalama (Genel)
Unlocks real Mainnet signing for all Solana, EVM & API wallets.	Открывает реальную подпись в Mainnet для всех кошельков Solana, EVM и API.	Desbloquea la firma real en Mainnet para todas las billeteras Solana, EVM y API.	为所有 Solana、EVM 和 API 钱包解锁真实主网签名。	모든 Solana, EVM 및 API 지갑의 실제 메인넷 서명을 잠금 해제합니다.	Tüm Solana, EVM ve API cüzdanları için gerçek Mainnet imzalamasını açar.
Mainnet signing enabled	Подпись в Mainnet включена	Firma en Mainnet habilitada	已启用主网签名	메인넷 서명이 활성화되었습니다	Mainnet imzalama etkinleştirildi
Mainnet · Locked	Mainnet · Заблокировано	Mainnet · Bloqueado	主网 · 已锁定	메인넷 · 잠김	Mainnet · Kilitli
Mainnet Live	Mainnet активен	Mainnet activo	主网已开启	메인넷 활성	Mainnet Canlı
Mainnet signing is enabled for Solana, EVM & API wallets.	Подпись в Mainnet включена для кошельков Solana, EVM и API.	La firma en Mainnet está habilitada para billeteras Solana, EVM y API.	已为 Solana、EVM 和 API 钱包启用主网签名。	Solana, EVM 및 API 지갑의 메인넷 서명이 활성화되어 있습니다.	Solana, EVM ve API cüzdanları için Mainnet imzalama etkin.
Enable Mainnet	Включить Mainnet	Activar Mainnet	启用主网	메인넷 활성화	Mainnet'i Etkinleştir
Set RPC	Настроить RPC	Configurar RPC	设置 RPC	RPC 설정	RPC Ayarla
Set Default RPC (Helius recommended)	Настроить RPC по умолчанию (рекомендуется Helius)	Configurar RPC predeterminado (se recomienda Helius)	设置默认 RPC（推荐 Helius）	기본 RPC 설정 (Helius 권장)	Varsayılan RPC'yi ayarla (Helius önerilir)
Wallet tools	Инструменты кошелька	Herramientas de billetera	钱包工具	지갑 도구	Cüzdan araçları
Spend Caps	Лимиты расходов	Límites de gasto	支出上限	지출 한도	Harcama Limitleri
Permissions & Guardrails	Права и ограничения	Permisos y límites	权限与防护	권한 및 안전장치	İzinler ve Korumalar
RPC Endpoint	RPC-узел	Punto RPC	RPC 节点	RPC 엔드포인트	RPC Uç Noktası
Manage Wallet	Управление кошельком	Gestionar billetera	管理钱包	지갑 관리	Cüzdanı Yönet
Vault Protection	Защита хранилища	Protección de bóveda	金库保护	볼트 보호	Kasa Koruması
Quick-Trade Caps	Лимиты быстрых сделок	Límites de trade rápido	快捷交易上限	빠른 거래 한도	Hızlı İşlem Limitleri
Bot Spend Caps	Лимиты бота	Límites del bot	机器人支出上限	봇 지출 한도	Bot Harcama Limitleri
Mining Caps	Лимиты майнинга	Límites de minería	挖矿上限	마이닝 한도	Madencilik Limitleri
1-click max (SOL)	Макс. в 1 клик (SOL)	Máx. en 1 clic (SOL)	一键上限 (SOL)	원클릭 최대 (SOL)	Tek tık maks (SOL)
Larger trades prompt password	Крупные сделки запрашивают пароль	Operaciones mayores piden contraseña	更大金额需密码确认	초과 거래 시 비밀번호 확인	Büyük işlemler parola ister
Larger sends prompt password	Крупные переводы запрашивают пароль	Envíos mayores piden contraseña	更大转账需密码确认	초과 전송 시 비밀번호 확인	Büyük gönderimler parola ister
Applied to autonomous rounds	Применяется к авто-раундам	Aplicado a rondas automáticas	适用于自动挖矿回合	자동 라운드에 적용	Otomatik turlara uygulanır
Swaps & orders only · Bots cannot withdraw	Только свопы и ордера · Боты не могут выводить	Solo swaps y órdenes · Los bots no pueden retirar	仅限兑换与挂单 · 机器人无法提现	스왑·주문 전용 · 봇 출금 불가	Yalnızca takas ve emirler · Botlar çekim yapamaz
Cold storage · Owner password required for every send · Blocked from bots.	Холодное хранение · Пароль владельца для каждого перевода · Заблокировано для ботов.	Almacenamiento frío · Contraseña requerida en cada envío · Bloqueado para bots.	冷存储 · 每次转出均需所有者密码确认 · 禁止机器人访问。	콜드 스토리지 · 모든 전송 시 소유자 비밀번호 필요 · 봇 접근 차단.	Soğuk depolama · Her gönderim için sahip parolası gerekir · Botlara kapalı.
Recipient Allowlist	Список получателей	Lista de destinatarios	收款人白名单	수신자 허용 목록	Alıcı İzin Listesi
Optional: leave empty to allow owner-confirmed sends to any address, or list addresses to restrict Vault withdrawals.	Необязательно: оставьте пустым для переводов на любой адрес с паролем или укажите адреса для ограничения вывода из хранилища.	Opcional: déjalo vacío para enviar a cualquier dirección con confirmación o lista direcciones para restringir retiros de la bóveda.	可选：留空则允许经所有者确认转至任意地址，或填写地址以限制金库提现目标。	선택 사항: 비워 두면 소유자 확인 후 모든 주소로 전송 가능하며, 주소를 지정하면 볼트 출금 대상을 제한합니다.	İsteğe bağlı: sahip onaylı herhangi bir adrese gönderim için boş bırakın veya Kasa çekimlerini kısıtlamak için adres listeleyin.
Wallet ready	Кошелёк готов	Billetera lista	钱包已就绪	지갑 준비 완료	Cüzdan hazır
Scatter	Точечный график	Dispersión	散点图	산점도	Dağılım
Local only · choose a provider	Только локально · выберите провайдера	Solo local · elige un proveedor	仅本地 · 选择提供商	로컬 전용 · 제공자 선택	Yalnızca yerel · sağlayıcı seçin
Some trading accounts could not be loaded. Refresh to retry.	Не удалось загрузить некоторые торговые счета. Обновите страницу, чтобы повторить попытку.	No se pudieron cargar algunas cuentas de trading. Actualiza para volver a intentarlo.	部分交易账户加载失败。请刷新重试。	일부 거래 계좌를 불러오지 못했습니다. 새로고침하여 다시 시도하세요.	Bazı işlem hesapları yüklenemedi. Tekrar denemek için yenileyin.
Account unavailable. Select an account again.	Счёт недоступен. Выберите счёт заново.	Cuenta no disponible. Vuelve a elegir una cuenta.	账户不可用。请重新选择账户。	계좌를 사용할 수 없습니다. 계좌를 다시 선택하세요.	Hesap kullanılamıyor. Yeniden bir hesap seçin.
Imported draft	Импортированный черновик	Borrador importado	已导入的草稿	가져온 초안	İçe aktarılan taslak
Review and replay	Проверить и воспроизвести	Revisar y reproducir	检查并回放	검토 및 재생	İncele ve yeniden oynat
Failed to rename cluster	Не удалось переименовать кластер	No se pudo cambiar el nombre del grupo	无法重命名集群	클러스터 이름 변경 실패	Küme adı değiştirilemedi
accounts	счета	cuentas	账户	계좌	hesap
Reclaim rent failed	Не удалось вернуть аренду	No se pudo recuperar el alquiler	租金回收失败	임대료 회수 실패	Kira geri alınamadı
Unlock Vault	Разблокировать хранилище	Desbloquear bóveda	解锁保险库	금고 잠금 해제	Kasanın kilidini aç
Lock signer vault	Заблокировать хранилище подписанта	Bloquear bóveda del firmante	锁定签名器保险库	서명기 금고 잠금	İmzalayanın kasasını kilitle
Batch Ops & Rent Reclaim	Пакетные операции и возврат аренды	Operaciones por lotes y recuperación de alquiler	批量操作与租金回收	일괄 작업 및 임대료 회수	Toplu işlemler ve kira iadesi
Address Book	Адресная книга	Libreta de direcciones	地址簿	주소록	Adres defteri
Export CSV (Standard)	Экспорт CSV (стандартный)	Exportar CSV (estándar)	导出 CSV（标准）	CSV 내보내기(표준)	CSV dışa aktar (Standart)
Export CSV (Koinly)	Экспорт CSV (Koinly)	Exportar CSV (Koinly)	导出 CSV（Koinly）	CSV 내보내기(Koinly)	CSV dışa aktar (Koinly)
Export CSV (CoinTracker)	Экспорт CSV (CoinTracker)	Exportar CSV (CoinTracker)	导出 CSV（CoinTracker）	CSV 내보내기(CoinTracker)	CSV dışa aktar (CoinTracker)
Signer vault locked.	Хранилище подписанта заблокировано.	Bóveda del firmante bloqueada.	签名器保险库已锁定。	서명기 금고가 잠겼습니다.	İmzalayanın kasası kilitlendi.
Failed to lock vault	Не удалось заблокировать хранилище	No se pudo bloquear la bóveda	无法锁定保险库	금고 잠금 실패	Kasa kilitlenemedi
Live open	Открыто в реальном режиме	Abiertas en real	实盘未平仓	실거래 미결제	Gerçek işlemde açık
Review imported workflow	Проверить импортированный процесс	Revisar flujo importado	检查导入的工作流	가져온 워크플로 검토	İçe aktarılan iş akışını incele
Paper uses fresh market data. This review expires in five minutes and allows one run.	Симуляция использует актуальные рыночные данные. Проверка действует пять минут и разрешает один запуск.	La simulación usa datos de mercado recientes. Esta revisión caduca en cinco minutos y permite una ejecución.	模拟交易使用最新行情。此审核五分钟内有效，只允许执行一次。	모의 거래는 최신 시세를 사용합니다. 이 검토는 5분간 유효하며 한 번 실행할 수 있습니다.	Simülasyon güncel piyasa verilerini kullanır. Bu inceleme beş dakika geçerlidir ve tek çalıştırmaya izin verir.
Replay uses closed candles. It cannot place orders, contact a model or activate a schedule.	Повтор использует закрытые свечи. Он не может размещать заявки, обращаться к модели или включать расписание.	La reproducción usa velas cerradas. No puede enviar órdenes, consultar modelos ni activar horarios.	回放使用已收盘的蜡烛图，无法下单、调用模型或启用计划。	재생은 마감된 캔들을 사용하며 주문, 모델 호출, 일정 활성화를 할 수 없습니다.	Tekrar kapalı mumları kullanır. Emir veremez, modele ulaşamaz veya zamanlamayı etkinleştiremez.
Run once in Paper	Запустить симуляцию один раз	Simular una vez	模拟执行一次	모의 거래 한 번 실행	Simülasyonda bir kez çalıştır
Replay draft	Воспроизвести черновик	Reproducir borrador	回放草稿	초안 재생	Taslağı yeniden oynat
Saved. Review the new revision before running.	Сохранено. Проверьте новую версию перед запуском.	Guardado. Revisa la nueva versión antes de ejecutar.	已保存。请在运行前检查新版本。	저장했습니다. 실행 전에 새 버전을 검토하세요.	Kaydedildi. Çalıştırmadan önce yeni sürümü inceleyin.
chunks	блоки	bloques	分块	블록	parça
estimated before database overhead	оценка без накладных расходов базы данных	estimación sin la sobrecarga de la base de datos	估算值不含数据库开销	데이터베이스 오버헤드 제외 추정치	veritabanı ek yükü hariç tahmin
skipped rows	пропущенные строки	filas omitidas	已跳过的行	건너뛴 행	atlanan satırlar
Retry this upload to fill missing bars. Confirmed rows are preserved.	Повторите загрузку для заполнения пропусков в свечах. Подтверждённые строки сохранятся.	Reintenta la carga para completar las velas que faltan. Se conservan las filas confirmadas.	请重试上传以补齐缺失的 K 线。已确认的行会保留。	누락된 봉을 채우려면 다시 업로드하세요. 확인된 행은 유지됩니다.	Eksik mumları tamamlamak için yüklemeyi yeniden deneyin. Onaylanan satırlar korunur.
Live equity unavailable	Капитал реального счёта недоступен	Capital de la cuenta real no disponible	实盘账户净值不可用	실거래 계좌 순자산 확인 불가	Gerçek hesap özkaynağı alınamadı
Paper fills	Симулированные исполнения	Ejecuciones simuladas	模拟成交	모의 체결	Simüle işlemler
Book depth	Глубина стакана	Profundidad del libro	订单簿深度	호가 깊이	Emir defteri derinliği
Fill policy	Правило исполнения	Regla de ejecución	成交规则	체결 정책	Gerçekleşme kuralı
IOC · Allow partial	IOC · Частичное исполнение	IOC · Permitir ejecución parcial	IOC · 允许部分成交	IOC · 부분 체결 허용	IOC · Kısmi gerçekleşmeye izin ver
FOK · Full size only	FOK · Только полностью	FOK · Solo ejecución completa	FOK · 仅允许全部成交	FOK · 전량 체결만 허용	FOK · Yalnızca tam miktar
One fresh snapshot per order, up to 25 levels. Immediate taker fee, no extra slippage, latency or queue. Unfilled size is cancelled.	На заявку берётся один свежий снимок до 25 уровней. Комиссия тейкера взимается сразу, без дополнительного проскальзывания, задержки и очереди. Остаток отменяется.	Una captura reciente por orden, hasta 25 niveles. Comisión de taker inmediata, sin deslizamiento adicional, latencia ni cola. Se cancela la parte sin ejecutar.	每笔订单使用一个最新快照，最多 25 档。立即收取吃单费，无额外滑点、延迟或排队。未成交部分将取消。	주문당 최대 25단계의 최신 스냅샷 하나를 사용합니다. 추가 슬리피지, 지연, 대기열 없이 테이커 수수료가 즉시 적용되며 미체결 수량은 취소됩니다.	Her emir için en fazla 25 seviyeli tek güncel görüntü kullanılır. Alıcı ücreti anında uygulanır, ek kayma, gecikme veya sıra yoktur. Kalan miktar iptal edilir.
Live drawdown circuit breaker	Защита от просадки реального счёта	Corte por caída de capital real	实盘回撤熔断	실거래 낙폭 차단기	Gerçek işlem düşüş kesicisi
Review connected accounts before resetting the live peak.	Проверьте подключённые счета перед сбросом пика реального капитала.	Revisa las cuentas conectadas antes de reiniciar el máximo real.	重置实盘净值峰值前，请检查已连接的账户。	실거래 최고치를 초기화하기 전에 연결된 계좌를 검토하세요.	Gerçek hesap zirvesini sıfırlamadan önce bağlı hesapları inceleyin.
Refresh the selected wallet before claiming.	Обновите данные выбранного кошелька перед получением.	Actualiza la billetera seleccionada antes de reclamar.	领取前请刷新所选钱包。	수령 전에 선택한 지갑을 새로 고치세요.	Talep etmeden önce seçilen cüzdanı yenileyin.
SOL before fees	SOL до комиссий	SOL antes de comisiones	扣费前的 SOL	수수료 차감 전 SOL	Ücretlerden önce SOL
Layout could not be saved. Changes remain in this window.	Не удалось сохранить макет. Изменения остались в этом окне.	No se pudo guardar el diseño. Los cambios quedan en esta ventana.	无法保存布局。更改仅保留在此窗口中。	레이아웃을 저장하지 못했습니다. 변경 사항은 이 창에 남아 있습니다.	Düzen kaydedilemedi. Değişiklikler bu pencerede kaldı.
Layout changed in another window. Local edits are unsaved.	Макет изменён в другом окне. Локальные правки не сохранены.	El diseño cambió en otra ventana. Los cambios locales no se guardaron.	布局已在其他窗口中更改。本地编辑尚未保存。	다른 창에서 레이아웃이 변경되었습니다. 이 창의 수정 사항은 저장되지 않았습니다.	Düzen başka bir pencerede değişti. Yerel değişiklikler kaydedilmedi.
Devices	Устройства	Dispositivos	设备	기기	Cihazlar
Add device	Добавить устройство	Añadir dispositivo	添加设备	기기 추가	Cihaz ekle
This device	Это устройство	Este dispositivo	此设备	현재 기기	Bu cihaz
Open on your other device	Откройте на другом устройстве	Abre en tu otro dispositivo	在另一台设备上打开	다른 기기에서 열기	Diğer cihazınızda açın
Device list unavailable	Список устройств недоступен	Lista de dispositivos no disponible	无法获取设备列表	기기 목록을 불러올 수 없습니다	Cihaz listesi kullanılamıyor
Use an approved device or a setup link.	Используйте разрешённое устройство или ссылку настройки.	Usa un dispositivo autorizado o un enlace de configuración.	请使用已授权设备或设置链接。	승인된 기기 또는 설정 링크를 사용하세요.	Onaylı bir cihaz veya kurulum bağlantısı kullanın.
Open Fased	Открыть Fased	Abrir Fased	打开 Fased	Fased 열기	Fased'i Aç
Open Fased on this computer.	Откройте Fased на этом компьютере.	Abre Fased en este equipo.	在这台计算机上打开 Fased。	이 컴퓨터에서 Fased를 여세요.	Fased'i bu bilgisayarda açın.
Reopen Fased to connect.	Откройте Fased снова для подключения.	Vuelve a abrir Fased para conectar.	重新打开 Fased 以连接。	연결하려면 Fased를 다시 여세요.	Bağlanmak için Fased'i yeniden açın.
Use password	Войти с паролем	Usar contraseña	使用密码	비밀번호 사용	Şifre kullan
Recovery	Восстановление	Recuperación	恢复	복구	Kurtarma
Run on this instance	Выполните на этом экземпляре	Ejecuta en esta instancia	在此实例执行	이 인스턴스에서 실행	Bu örnekte çalıştır
Use this installation’s recovery commands.	Используйте команды восстановления этой установки.	Usa los comandos de recuperación de esta instalación.	请使用此安装的恢复命令。	이 설치의 복구 명령을 사용하세요.	Bu kurulumun kurtarma komutlarını kullanın.
Restore	Восстановить	Restaurar	恢复	복원	Geri yükle
Invalid backup	Неверная резервная копия	Copia no válida	备份无效	잘못된 백업	Geçersiz yedek
Connected	Подключено	Conectado	已连接	연결됨	Bağlı
Verified	Проверено	Verificado	已验证	확인됨	Doğrulandı
Retry	Повторить	Reintentar	重试	다시 시도	Yeniden dene
API key	API-ключ	Clave API	API 密钥	API 키	API anahtarı
Credential operation failed	Ошибка доступа к ключу	Error al gestionar la clave	密钥操作失败	키 작업 실패	Kimlik bilgisi işlemi başarısız
RPC URL	URL RPC	URL RPC	RPC 地址	RPC URL	RPC URL
Delete note	Удалить заметку	Eliminar nota	删除笔记	메모 삭제	Notu sil
Save memory	Сохранить заметку	Guardar memoria	保存记忆	메모리 저장	Belleği kaydet
Remember	Запомнить	Recordar	记住	기억하기	Hatırla
Status	Состояние	Estado	状态	상태	Durum
messages	сообщений	mensajes	条消息	개 메시지	mesaj
runs	запусков	ejecuciones	次运行	회 실행	çalıştırma
Runs	Запуски	Ejecuciones	运行次数	실행 횟수	Çalıştırmalar
Archived	В архиве	Archivado	已归档	보관됨	Arşivlendi
Export JSON	Экспорт JSON	Exportar JSON	导出 JSON	JSON 내보내기	JSON Dışa Aktar
Loading…	Загрузка…	Cargando…	加载中…	불러오는 중…	Yükleniyor…
Search	Поиск	Buscar	搜索	검색	Ara
Archive conversation	Архивировать диалог	Archivar conversación	归档对话	대화 보관	Sohbeti arşivle
Archived conversations	Архив диалогов	Conversaciones archivadas	已归档对话	보관된 대화	Arşivlenen sohbetler
Day	День	Día	日期	요일	Gün
Time	Время	Hora	时间	시간	Saat
Weekly	Еженедельно	Semanalmente	每周	매주	Haftalık
Weekdays	По будням	Días laborables	工作日	평일	Hafta içi
Daily	Ежедневно	Diariamente	每天	매일	Günlük
Chat	Чат	Chat	聊天	채팅	Sohbet
Tasks	Задачи	Tareas	任务	작업	Görevler
Agents	Агенты	Agentes	智能体	에이전트	Ajanlar
More	Ещё	Más	更多	더 보기	Diğer
News	Новости	Noticias	资讯	뉴스	Haberler
Mining	Майнинг	Minería	挖矿	마이닝	Madencilik
Onchain	Ончейн	Onchain	链上	온체인	Zincir Üstü
Hyperliquid	Hyperliquid	Hyperliquid	Hyperliquid	Hyperliquid	Hyperliquid
Overview	Обзор	Resumen	概览	개요	Genel Bakış
Activity	Активность	Actividad	活动	활동	Etkinlik
Wallets	Кошельки	Billeteras	钱包	지갑	Cüzdanlar
Providers	Провайдеры	Proveedores	模型服务	제공업체	Sağlayıcılar
Settings	Настройки	Configuración	设置	설정	Ayarlar
Preferences	Интерфейс	Preferencias	偏好设置	환경설정	Tercihler
Appearance	Оформление	Apariencia	外观	화면 모드	Görünüm
Language	Язык	Idioma	语言	언어	Dil
Light	Светлая	Claro	浅色	라이트	Açık
Dark	Тёмная	Oscuro	深色	다크	Koyu
System	Системная	Sistema	跟随系统	시스템	Sistem
Main navigation	Основная навигация	Navegación principal	主导航	기본 탐색	Ana gezinme
Notifications	Уведомления	Notificaciones	通知	알림	Bildirimler
unread	непрочитанных	sin leer	未读	읽지 않음	okunmamış
Open the setup link from your installation.	Откройте ссылку настройки из установки.	Abre el enlace de configuración de la instalación.	打开安装程序提供的设置链接。	설치 프로그램의 설정 링크를 여세요.	Kurulumunuzdan kurulum bağlantısını açın.
Reopen Fased to finish setup.	Откройте Fased снова для завершения настройки.	Vuelve a abrir Fased para completar la configuración.	重新打开 Fased 以完成设置。	설정을 마치려면 Fased를 다시 여세요.	Kurulumu tamamlamak için Fased'i yeniden açın.
Local	Локально	Local	本地	로컬	Yerel
Remote	Удалённо	Remoto	远程	원격	Uzak
Preview	Предпросмотр	Vista previa	预览	미리보기	Önizleme
Instance location	Подключённый экземпляр	Ubicación de la instancia	实例位置	인스턴스 위치	Örnek konumu
Sign out	Выйти	Cerrar sesión	退出登录	로그아웃	Oturumu kapat
Skip to workspace	Перейти к рабочей области	Ir al espacio de trabajo	跳转到工作区	작업 공간으로 건너뛰기	Çalışma alanına geç
Close dialog	Закрыть окно	Cerrar diálogo	关闭对话框	대화 상자 닫기	Pencereyi kapat
Memory	Память	Memoria	记忆	메모리	Bellek
Agent	Агент	Agente	智能体	에이전트	Ajan
New task	Новая задача	Nueva tarea	新建任务	새 작업	Yeni görev
Task name	Название задачи	Nombre de la tarea	任务名称	작업 이름	Görev adı
Schedule	Расписание	Horario	计划	일정	Program
Run now	Запустить	Ejecutar ahora	立即运行	지금 실행	Şimdi çalıştır
Pause	Приостановить	Pausar	暂停	일시 중지	Duraklat
Resume	Продолжить	Reanudar	恢复	재개	Sürdür
Cancel	Отмена	Cancelar	取消	취소	İptal
Save	Сохранить	Guardar	保存	저장	Kaydet
Remove	Удалить	Eliminar	移除	삭제	Kaldır
Edit	Изменить	Editar	编辑	편집	Düzenle
Result	Результат	Resultado	结果	결과	Sonuç
Sources	Источники	Fuentes	来源	출처	Kaynaklar
Search conversations	Поиск диалогов	Buscar conversaciones	搜索对话	대화 검색	Sohbetlerde ara
Message	Сообщение	Mensaje	消息	메시지	Mesaj
Send	Отправить	Enviar	发送	보내기	Gönder
Stop	Остановить	Detener	停止	중지	Durdur
Remember this	Запомнить	Recordar esto	记住这条	기억하기	Bunu hatırla
Preferences cannot be saved in this browser.	Браузер не сохраняет настройки интерфейса.	Este navegador no puede guardar las preferencias.	此浏览器无法保存偏好设置。	이 브라우저에서 환경설정을 저장할 수 없습니다.	Tercihler bu tarayıcıda kaydedilemiyor.
Fixture	Тест	Prueba	测试	테스트	Test verisi
fixture-openai-v1	Тест OpenAI	Prueba OpenAI	OpenAI 测试	OpenAI 테스트	OpenAI testi
OpenAI test	Тест OpenAI	Prueba OpenAI	OpenAI 测试	OpenAI 테스트	OpenAI testi
Paper only	Только на бумаге	Solo simulación	仅模拟	모의 전용	Yalnızca deneme
Step 1 of 2	Шаг 1 из 2	Paso 1 de 2	第 1 步，共 2 步	1/2단계	Adım 1 / 2
Create Owner Password	Создайте пароль владельца	Crear contraseña de propietario	创建所有者密码	소유자 비밀번호 만들기	Sahip Parolası Oluştur
Required once to protect server unlock and wallet custody.	Требуется один раз для защиты разблокировки сервера и хранения кошельков.	Se requiere una vez para proteger el desbloqueo del servidor y la custodia de carteras.	只需设置一次，用于保护服务器解锁与钱包托管。	서버 잠금 해제와 지갑 보관을 보호하기 위해 한 번 필요합니다.	Sunucu kilidi açma ve cüzdan korumasını güvenceye almak için bir kez gereklidir.
Protects wallet custody and session unlock on this computer.	Защищает хранение кошельков и разблокировку сессии на этом компьютере.	Protege la custodia de carteras y el desbloqueo de sesión en este equipo.	保护此计算机上的钱包托管与会话解锁。	이 컴퓨터의 지갑 보관과 세션 잠금 해제를 보호합니다.	Bu bilgisayarda cüzdan korumasını ve oturum kilidi açmayı güvenceye alır.
New owner password	Новый пароль владельца	Nueva contraseña de propietario	新所有者密码	새 소유자 비밀번호	Yeni sahip parolası
At least 6 characters	Минимум 6 символов	Al menos 6 caracteres	至少 6 个字符	최소 6자	En az 6 karakter
Set password & continue	Установить пароль и продолжить	Establecer contraseña y continuar	设置密码并继续	비밀번호 설정 후 계속	Parolayı ayarla ve devam et
Skip for now	Пропустить пока	Omitir por ahora	暂时跳过	지금 건너뛰기	Şimdilik atla
Open the 1-click setup link from your server terminal, or paste the pairing code below.	Откройте ссылку настройки в 1 клик из терминала сервера или вставьте код привязки ниже.	Abre el enlace de configuración en 1 clic desde la terminal de tu servidor o pega el código de emparejamiento abajo.	请打开服务器终端中的一键设置链接，或在下方粘贴配对码。	서버 터미널의 원클릭 설정 링크를 열거나 아래에 페어링 코드를 붙여넣으세요.	Sunucu terminalinizdeki tek tıkla kurulum bağlantısını açın veya aşağıdaki eşleştirme kodunu yapıştırın.
Owner Password	Пароль владельца	Contraseña de propietario	所有者密码	소유자 비밀번호	Sahip Parolası
Set	Задан	Configurada	已设置	설정됨	Ayarlandı
Protects Fased unlock, Passkey enrollment, and wallet custody.	Защищает разблокировку Fased, регистрацию Passkey и хранение кошельков.	Protege el desbloqueo de Fased, el registro de Passkey y la custodia de carteras.	保护 Fased 解锁、Passkey 注册与钱包托管。	Fased 잠금 해제, 패스키 등록 및 지갑 보관을 보호합니다.	Fased kilidi açmayı, Passkey kaydını ve cüzdan korumasını güvenceye alır.
Set an Owner Password to protect unlock and wallet custody.	Установите пароль владельца для защиты разблокировки и хранения кошельков.	Establece una contraseña de propietario para proteger el desbloqueo y la custodia de carteras.	设置所有者密码以保护解锁和钱包托管。	잠금 해제와 지갑 보관을 보호하려면 소유자 비밀번호를 설정하세요.	Kilit açmayı ve cüzdan korumasını güvenceye almak için bir Sahip Parolası belirleyin.
Set password	Задать пароль	Establecer contraseña	设置密码	비밀번호 설정	Parolayı ayarla
Use at least 12 characters.	Используйте минимум 12 символов.	Usa al menos 12 caracteres.	请至少使用 12 个字符。	최소 12자를 입력하세요.	En az 12 karakter kullanın.
At least 8 characters	Минимум 8 символов	Al menos 8 caracteres	至少 8 个字符	최소 8자	En az 8 karakter
Use at least 8 characters.	Используйте минимум 8 символов.	Usa al menos 8 caracteres.	请至少使用 8 个字符。	최소 8자를 입력하세요.	En az 8 karakter kullanın.
Use at least 6 characters.	Используйте минимум 6 символов.	Usa al menos 6 caracteres.	请至少使用 6 个字符。	최소 6자를 입력하세요.	En az 6 karakter kullanın.
Failed to set owner password.	Не удалось установить пароль владельца.	No se pudo establecer la contraseña de propietario.	设置所有者密码失败。	소유자 비밀번호를 설정하지 못했습니다.	Sahip parolası ayarlanamadı.
Owner Password saved.	Пароль владельца сохранён.	Contraseña de propietario guardada.	所有者密码已保存。	소유자 비밀번호가 저장되었습니다.	Sahip Parolası kaydedildi.
`;
