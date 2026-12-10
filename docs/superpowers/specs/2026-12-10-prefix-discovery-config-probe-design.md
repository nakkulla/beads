---
scope:
  - internal/storage/issueops/external_discovery.go
  - internal/storage/issueops/external_resolution_test.go
  - internal/storage/issueops/external_discovery_test.go
---
# 접두사 탐색이 config 테이블 없는 DB를 조회하지 않게 한다

## 목표

공유 dolt 서버의 오류 로그 `~/Library/Logs/projectmgr/dolt-server.err`에 쌓이는 `table not found: config` 경고를 bd 쪽 원인에서 없앤다. 경고는 교차 rig 접두사 탐색이 `config` 테이블이 없는 DB(`information_schema`, `mysql`)까지 조회해서 생긴다. 탐색이 `config` 테이블이 있는 DB만 조회하도록 바꾼다. 외부 의존 판정 결과는 바꾸지 않는다. 로그 크기 상한은 dotfiles-1r3wj의 `dolt-log-trim` job(dotfiles PR #820)이 맡으므로 다루지 않는다.

## 검증된 전제

2026-12-10 22:40~22:50 KST에 Mac Studio 공유 서버(127.0.0.1:13307)에서 읽기 조회만으로 확인했다.

- 실패하는 질의: `internal/storage/issueops/external_discovery.go`의 `discoverPrefixMap`이 `SHOW DATABASES`로 서버의 모든 DB를 나열한 뒤, 자기 DB를 뺀 각 DB에 `readIssuePrefix`로 ``SELECT value FROM `<db>`.config WHERE `key` = 'issue_prefix'``를 보낸다. `readIssuePrefix`는 오류를 삼키고 "rig 아님"으로 처리하지만, 서버는 실패한 질의마다 warning 한 줄을 남긴다.
- 줄 수: 서버 DB 27개 가운데 `config` 테이블이 없는 DB는 `information_schema`와 `mysql` 둘뿐이다(`information_schema.tables`에서 `table_name='config'`인 스키마 25개). 그래서 탐색 한 번에 정확히 2줄이 남는다. 이 rig에서 `bd sql`로 `mysql`.config와 `information_schema`.config를 각각 조회하면 `connectionDb=beads` 경고가 한 줄씩 늘었고, `kmsg`.config는 0줄이었다.
- 발생 조건: `bd ready`는 `ResolveReadyExternalBlocksInTx`에서 `dependencies`·`wisp_dependencies`의 막는 외부 의존(`blocks`, `conditional-blocks`이며 `depends_on_external`이 있는 행)을 모으고, 하나라도 있으면 탐색을 돈다. 막는 외부 의존이 있는 rig 14개(beads_ui 121, cortex 76, dotfiles 65 등)가 로그 끝 60MB에서 경고를 남긴 DB 14개와 일치한다. 막는 외부 의존이 0개인 kmsg 등은 0줄이다. 출처 측정의 "ops 2줄/kmsg 0줄" 차이는 스키마나 마이그레이션 차이가 아니라 이 의존의 유무다(ops 1개, kmsg 0개).
- 다른 호출자: 같은 탐색을 `IsCrossPrefixTarget`과 `ValidateExternalDepTarget`도 쓴다. 막는 외부 의존이 없는 herdr의 유일한 경고 2줄(2026-12-10 01:59:29)은 `discovered-from` 외부 의존 `herdr-wms → UI-tq32` 생성 시각과 같다. 그래서 수정은 `ready` 경로가 아니라 탐색 함수 자체에 둔다.
- 호출 빈도: beads-ui가 각 저장소에 `bd --sandbox ready`를 주기적으로 불러 시간당 약 9,500줄, 하루 약 68MB가 쌓인다(출처 beads-osu 본문 측정).
- 대체 질의: `SELECT table_schema FROM information_schema.tables WHERE table_name='config'`는 같은 서버에서 25개 스키마 이름(`ProjectVault`처럼 대소문자 보존)을 돌려줬고 경고를 남기지 않았다. `bd sql` 호출 기준 소요 시간은 `SHOW DATABASES`와 같은 0.30~0.34초다.
- 기존 시험 `external_resolution_test.go`의 `expectDiscovery`는 `SHOW DATABASES`를 포함한 탐색 질의 순서를 sqlmock으로 고정한다. `external_discovery_test.go`도 이 도우미를 쓴다. 실제 Dolt 컨테이너로 탐색을 거치는 시험은 `internal/storage/domain/db/issue_usecase_test.go`의 `mixedDepTargetClassification` 하나다(다른 접두사 의존 대상 추가 → `unknown prefix` 판정, 호출 경로 `dependency.go`의 `pickDepTargetColumn`). 서버 경고 줄 수를 재는 시험은 없다.

## 변경

1. `discoverPrefixMap`의 후보 DB 나열을 `SHOW DATABASES`에서 `information_schema.tables`의 `table_name = 'config'` 스키마 목록으로 바꾼다. `config` 테이블이 없는 DB는 후보에 들어가지 않아 조회하지 않는다.
2. 나머지 동작은 그대로 둔다. 자기 DB 제외, `externalDBNameRE` 허용 목록, `issue_prefix`가 없거나 비거나 자기 접두사와 같은 DB 제외, 같은 접두사를 둘 이상이 주장할 때의 `ambiguous` 처리, 이름 정렬이 그 대상이다. 목록 조회 자체가 실패하면 지금처럼 오류를 돌려주고, 호출자별 처리도 지금과 같다. `bd ready`의 `resolveExternalRefs`는 모든 외부 참조를 막힘으로 두고(fail-closed), `ValidateExternalDepTarget`은 오류를 돌려주고, `IsCrossPrefixTarget`은 `false`를 돌려준다.
3. `readIssuePrefix`의 오류 흡수는 유지한다. 나열과 조회 사이에 DB가 지워지는 경합 같은 드문 경우에 탐색 전체가 실패하지 않게 하기 위해서다.
4. 함수 주석(`discoverPrefixMap`, `readIssuePrefix`, `listDatabases`의 대체 함수)을 새 나열 방식에 맞춘다.

버전 갱신(`cmd/bd/version.go`)과 릴리스 발행은 이 작업에 넣지 않는다. 포크 발행은 beads-e6y의 발행 흐름(또는 사용자가 정한 수동 발행)이 맡는다.

## 검증

- 실패 먼저 시험: `config` 테이블이 없는 DB가 서버에 있어도 탐색이 그 DB에 `config` 조회를 보내지 않음을 고정한다. sqlmock은 예상 밖 질의에 오류만 돌려주고 `readIssuePrefix`가 그 오류를 삼키므로, 예상 목록만으로는 그런 조회를 잡지 못한다. 그래서 시험은 `DBTX`를 감싸 실제로 보낸 질의 문장을 모두 기록하고, `mysql`·`information_schema`처럼 `config`가 없는 DB를 가리키는 `config` 조회가 하나도 없음을 단언한다. 시험 속 서버에는 `config`가 있는 rig와 없는 DB(`mysql`, `information_schema`)가 함께 있다. 가짜 DB는 순서와 무관하게 `SHOW DATABASES`(모든 DB)와 새 나열 질의(`config`가 있는 DB만)에 모두 답한다. 한쪽에만 답하면 수정 전 코드가 나열에서 실패해 조회까지 가지 않고 단언이 공허하게 통과하기 때문이다. 같은 시험이 탐색 성공과 rig 접두사 매핑도 함께 단언한다. 수정 전 코드에서 이 시험이 `config` 없는 DB 조회 단언으로 실패함을 확인하고 기록한다.
- `expectDiscovery`를 새 질의 순서로 고친 뒤 기존 외부 의존 시험(`TestResolveExternalRefs_*`, `TestIsCrossPrefixTarget_*`, `TestValidateExternalDepTarget`, `TestResolveReadyExternalBlocks_*`)이 판정을 바꾸지 않고 통과한다. 목록 조회 실패 시 막는 쪽 처리 시험(`TestResolveExternalRefs_DiscoveryFailureFailsClosed`)은 새 나열 질의의 실패로 옮긴다. 실제 Dolt 컨테이너에서 새 나열 질의가 동작함은 기존 `mixedDepTargetClassification`이 통과하는 것으로 확인한다.
- 일회용 서버 재현: 임시 디렉터리에 dolt sql-server를 따로 띄우고(공유 서버 13307과 그 설정은 건드리지 않는다), bd rig 두 개(A, B)를 만든 뒤 A에 B 이슈를 가리키는 막는 외부 의존을 하나 둔다. A에서 수정 전 바이너리와 수정 후 바이너리로 `bd ready --json`을 각각 5번 부르고, 그 서버 로그의 `table not found: config` 줄 수를 센다. 수정 전에는 호출마다 그 서버의 `config` 없는 DB 수만큼(보통 2줄) 쌓이고, 수정 후에는 0줄이어야 한다. B 이슈가 열려 있을 때와 닫혔을 때 두 바이너리의 `ready` 결과(막힘 여부)가 같아야 한다. 명령과 줄 수를 완료 보고서에 남긴다.
- `make test`가 통과한다.

## 착지 뒤 확인

1. 이 수정이 든 포크 릴리스가 설치되고 beads-ui가 그 바이너리를 쓰기 시작할 때까지 공유 서버 로그는 줄지 않는다. 현재 beads-ui는 판본이 고정된 `1.2.0-fork.3/bd` 경로를 부른다.
2. 새 판본이 설치되면 `dolt-server.err` 크기를 먼저 적고, 10분 동안 새로 추가된 바이트에서 `table not found: config` 줄을 센다. 그 구간 안에 막는 외부 의존이 있는 rig(예: dotfiles, beads_ui)에서 beads-ui가 쓰는 새 바이너리로 `bd ready --json`을 한 번 이상 성공시킨다. 실행한 판본·rig와 경고 증가량을 함께 기록하고, 증가량 0이면 성공이다. 줄이 남으면 해당 줄의 `connectionDb`와 그 시각의 bd 판본을 확인해 다른 발생원인지 가린다.
3. 이 확인은 Worker 완료 조건이 아니다. 이 저장소에는 아직 `repo-ops/config.toml`의 `[deploy]` 선언이 없어 착지 뒤 자동 경로가 없다(발행 자동화는 beads-e6y가 만든다). 그래서 구현 세션은 완료 보고서 `남은 것`에 위 2단계를 운영자 인계로 적고, 릴리스 설치 뒤 운영자가 한다.

## 결정 (ADR 후보)

- 탐색 후보를 `config` 테이블이 있는 DB로 미리 거른다 → ADR 아님. 한 파일 안의 구현 선택이고(기본 제외), 근거는 함수 주석에 둘 수 있다. 기존 ADR 0001(다중 원격)·0002(`bd init` 안전 불변식)와 겹치지 않는다.
