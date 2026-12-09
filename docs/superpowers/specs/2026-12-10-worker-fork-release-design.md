---
scope:
  - cmd/bd/version.go
  - .github/workflows/fork-release.yml
  - .goreleaser.fork.yml
  - repo-ops/
  - scripts/bdui-managed-deploy.sh
  - scripts/verify-cgo.sh
  - docs/agents/repo-ops.toml
---
# 포크 Worker가 bd를 발행하고 dotfiles에 인계한다

## 목표

nakkulla/beads의 main에 변경이 착지할 때마다 자체 Worker가 네 플랫폼용 실행 파일을 검증해 GitHub Releases에 발행한다. Mac Studio 설치는 dotfiles-1p5so가 해당 판본을 검증하고 공통 잠금을 병합한 뒤 맡는다. 2026-12-10 사용자가 보류했던 beads-e6y의 재개를 선택했다.

## 검증된 전제

- 포크 기준 커밋은 5a25ab9eeb5c1445e4308cbcfa3226620a6217e7이다. 기존 발행은 태그와 cmd/bd/version.go를 대조하고 Linux 두 종류와 macOS 두 종류를 만든다 — .github/workflows/fork-release.yml, .goreleaser.fork.yml.
- 기존 배포 선언은 관리형 스크립트를 호출하고 그 스크립트는 make install-force로 Mac의 일반 bd를 교체한다 — docs/agents/repo-ops.toml, scripts/bdui-managed-deploy.sh:131.
- 기존 v1.2.0-fork.3에는 네 tar.gz 파일이 이미 공개돼 있다 — gh api repos/nakkulla/beads/releases/tags/v1.2.0-fork.3. 최초 활성화는 이 태그를 보존한다.
- 기존 Linux 교차 빌드에서 두 아키텍처의 CGO 검사와 ICU 의존성 검사를 통과했다. Linux 실행 검증은 기록에 남아 있지 않다 — bd show beads-e6y --json의 notes. 이 측정은 실행 검증을 대신하지 않는다.

## 발행과 재개

1. Worker의 포크 main 검증은 기존 make test의 빌드 태그와 시간 예산을 보존한다. 배포 대상 커밋에서 선언한 repo-ops 배포가 개별 착지 SHA를 처리한다. 이전 요청을 건너뛸 수 있는 배포에서는 마지막 발행 이후의 대상 착지를 계보 순서로 복구한다. 발행 자체의 버전 기록 커밋은 대상에서 제외한다.
2. 활성화 커밋을 최초 대상 L로 기록하고 이후 main 첫 부모 계보의 착지를 하나씩 처리한다. 이전 문서 착지와 기존 fork.3은 소급 발행하지 않는다. 각 L에서 main을 수정하지 않고 L을 유일한 부모로 갖는 릴리스 전용 커밋 R을 만든다. L→R의 변경은 cmd/bd/version.go의 버전 한 줄뿐이다. 태그는 R을 공유하는 유일한 ref다. L1 뒤에 L2가 이미 있어도 R1의 부모는 L1, R2의 부모는 L2다. 태그 생성만 허용하고 충돌은 원격 태그를 다시 읽는다. 동일한 L과 판본이면 R을 재사용하며 다른 내용이면 재발행하지 않는다. 착지 순서대로 같은 upstream의 마지막 공개 N에 1을 더하고 upstream이 바뀌면 1로 시작한다. 소스에서 upstream 버전을 읽고 포크 순번은 발행 기록과 대조한다.
3. 격리된 태그 소스에서 linux/amd64·arm64와 darwin/amd64·arm64를 빌드한다. 기존 CGO와 빌드 식별값, ICU 비의존성, macOS 서명과 아카이브 이름을 유지한다. Linux 두 아키텍처와 macOS 두 아키텍처에서 지원되는 실행 환경(에뮬레이션 포함)으로 버전·커밋 및 일회용 저장소 읽기·쓰기 검사를 수행한다. Linux는 Mac의 Colima/Docker에 각 linux 플랫폼을 지정해 실제 압축 파일을 풀고 실행한다. Mac arm64는 네이티브, amd64는 Rosetta로 실행한다. 플랫폼마다 버전·커밋과 격리 저장소 쓰기·읽기의 종료 상태를 남긴다. 런타임 기동·실행 실패는 해당 배포의 실패다. 공개나 새 기준점 기록 없이 같은 착지부터 재시도한다. Docker·Colima·Zig의 명령 경로는 확인했고 현재 Docker 기본 소켓은 연결되지 않았다. 배포를 켜기 전 대상 컨텍스트에서 네 실행 검사를 통과해야 한다.
4. 네 파일을 모두 검사한 뒤 초안 릴리스에 올리고 원격 바이트의 SHA-256을 대조한 뒤 공개한다. 태그 push로 종전 GitHub 빌드까지 시작되지 않도록 단일 발행자로 전환한다. 공개된 자산을 덮어쓰지 않는다. 재시도 시 같은 커밋·같은 파일은 재사용하고, 부분 업로드는 보관한 검증 파일에서 이어간다. 원격 내용이 다르면 충돌로 중단한다.
5. 공개 뒤 dotfiles가 설치한 bd-fork-release-intake에 표준입력 JSON 한 건을 전달한다. 필드는 schema=1, repo="nakkulla/beads", landing_sha=L, tag, tag_sha=R, assets=[{name,sha256}] 네 건이다. 성공은 종료 0과 표준출력 JSON의 bead_id, 실패는 0 이외다. 설치 전 점검 --check-current는 기존 fork.3에서 {"status":"already_locked"}와 작업 생성 0건을 확인한다. 명령 부재나 응답 유실 시 같은 입력으로 인계만 재시도한다. 작업 ID가 돌아오면 해당 SHA의 발행 기록에 저장한다. 재전송은 같은 작업 ID를 얻어야 한다. dotfiles 작업이 끝나기를 기다리며 Worker를 점유하지 않는다.

## 검증

- 기존 make test와 네 플랫폼 아카이브 형식은 보존 검사다. 포크 발행 테스트는 한 착지 두 번, 겹치는 착지 두 건, 버전 기록 커밋의 재진입, upstream 변경, 태그 충돌을 포함한다. 현재 배포는 태그를 만들지 않아 이 사례를 충족하지 못한다.
- 가짜 릴리스 저장소와 인계 수신기로 부분 업로드, 공개 후 응답 유실, 자산 불일치를 재현한다. 실패 때 배포 상태가 앞서지 않고 재시도가 중복 발행 없이 이어져야 한다. 기존 스크립트는 로컬 설치 결과만 읽어 이 경로를 검증하지 못한다.
- 배포 전후 Mac의 bd 포장 명령의 내용·대상·권한이 같아야 한다. 기존 스크립트의 설치 확인은 새 배포에서 네 공개 자산과 인계 작업 ID 확인으로 대체한다.

## 착지 뒤 확인

1. 수신기 배포가 확인된 dotfiles-1p5so의 종료가 구현 선행이다. 포크의 등록된 저장소와 remote가 일치하는지 확인하고 repo-ops/config.toml의 [verify]와 [deploy]가 repo-ops/script/verify 및 repo-ops/script/deploy를 가리키게 한다. 최신 Worker가 대상 커밋에서 읽는 이 선언이 실행 정본이다. 예전 docs/agents/repo-ops.toml의 설치 선언과 낡은 로컬 배포 오버라이드는 제거 대상이며 make install-force를 등록하지 않는다. 정상 등록 루트에서 선언 해석과 수신 명령의 설치판을 확인한 뒤 Worker가 최초 대상 커밋의 배포를 실행한다. 등록이나 수신기가 잘못되면 활성화 실패로 기록하고 같은 대상에서 다시 실행한다.
2. 기존 fork.3과 공통 핀을 읽어 최초 기준을 기록한다. 활성화 착지부터 실제 네 파일과 수락된 dotfiles 작업 ID를 확인한다. 첫 배포를 포함해 단계별 종료 상태와 마지막 성공 착지를 남긴다.
3. 중단되면 해당 착지의 태그, 검증 자산, 공개 상태, 인계 작업 ID 중 마지막 확인 지점에서 이어간다. Mac 설치 결과는 dotfiles-1p5so가 기록한다.

## 경계·후속

dotfiles-1p5so가 수신 명령 설치와 검증을 먼저 마친다. beads-e6y의 blocks 선행은 dotfiles-1p5so다. 완료 후 발행한 첫 작업의 Mac 설치는 dotfiles의 자동 업데이트 작업이 확인한다.

## 결정 (ADR 후보)

- 전제: ADR dotfiles/dotfiles-t0j2-2 — 주간 선택 승인 범위는 기존 주간 항목에 적용된다.
- 없음 — 두 저장소가 공유하는 발행·설치 권한과 기존 ADR 교체는 dotfiles-1p5so 스펙에 기록한다.
