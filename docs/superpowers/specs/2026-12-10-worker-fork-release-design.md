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
2. 착지당 소스 버전을 upstream-fork.N으로 기록한다. 같은 upstream에서는 N을 올리고 upstream 버전 변경 시 1부터 시작한다. 착지와 버전 기록 커밋의 대응을 영속적으로 확인할 수 있어야 한다. main 변경과 태그 발행은 기존 ref를 확인한 정상 push만 허용한다. 동시 착지로 기준점이 바뀌면 먼저 올린 결과를 읽어 처리 순서를 재계산한다. 기존 태그와 목표가 다르면 중단한다.
3. 격리된 태그 소스에서 linux/amd64·arm64와 darwin/amd64·arm64를 빌드한다. 기존 CGO와 빌드 식별값, ICU 비의존성, macOS 서명과 아카이브 이름을 유지한다. Linux 두 아키텍처와 macOS 두 아키텍처에서 지원되는 실행 환경(에뮬레이션 포함)으로 버전·커밋 및 일회용 저장소 읽기·쓰기 검사를 수행한다. 실행 환경을 준비할 수 없으면 미검증 플랫폼을 기록하고 발행을 보류한다.
4. 네 파일을 모두 검사한 뒤 초안 릴리스에 올리고 원격 바이트의 SHA-256을 대조한 뒤 공개한다. 태그 push로 종전 GitHub 빌드까지 시작되지 않도록 단일 발행자로 전환한다. 공개된 자산을 덮어쓰지 않는다. 재시도 시 같은 커밋·같은 파일은 재사용하고, 부분 업로드는 보관한 검증 파일에서 이어간다. 원격 내용이 다르면 충돌로 중단한다.
5. 공개 뒤 dotfiles가 설치한 로컬 명령에 저장소, 원래 착지 SHA, 태그, 태그 커밋 SHA, 네 파일 이름과 SHA-256을 전달한다. 작업 ID가 돌아오면 해당 SHA의 발행 기록에 저장한다. 재전송은 같은 작업 ID를 얻어야 한다. dotfiles 작업이 끝나기를 기다리며 Worker를 점유하지 않는다.

## 검증

- 기존 make test와 네 플랫폼 아카이브 형식은 보존 검사다. 포크 발행 테스트는 한 착지 두 번, 겹치는 착지 두 건, 버전 기록 커밋의 재진입, upstream 변경, 태그 충돌을 포함한다. 현재 배포는 태그를 만들지 않아 이 사례를 충족하지 못한다.
- 가짜 릴리스 저장소와 인계 수신기로 부분 업로드, 공개 후 응답 유실, 자산 불일치를 재현한다. 실패 때 배포 상태가 앞서지 않고 재시도가 중복 발행 없이 이어져야 한다. 기존 스크립트는 로컬 설치 결과만 읽어 이 경로를 검증하지 못한다.
- 배포 전후 Mac의 bd 포장 명령의 내용·대상·권한이 같아야 한다. 기존 스크립트의 설치 확인은 새 배포에서 네 공개 자산과 인계 작업 ID 확인으로 대체한다.

## 착지 뒤 확인

1. Worker 운영자는 현행 Worker가 실제 읽는 저장소 선언과 등록 루트를 대조해 새 검증·발행 경로만 활성화한다. 기존 직접 설치 경로를 되살리지 않는다. dotfiles 수신 명령이 먼저 준비됐는지 시험 인계로 확인한다.
2. 첫 활성화 때 이미 공개된 fork.3과 dotfiles의 같은 핀을 대조해 기존 기준으로 기록한다. 기존 릴리스나 태그가 바뀌지 않았는지 확인한다. 이후 실제 착지에서 발행된 네 파일과 수락된 dotfiles 작업 ID를 읽는다.
3. 중단되면 해당 착지의 태그, 검증 자산, 공개 상태, 인계 작업 ID 중 마지막 확인 지점에서 이어간다. Mac 설치 결과는 dotfiles-1p5so가 기록한다.

## 결정 (ADR 후보)

- 전제: ADR dotfiles/dotfiles-t0j2-2 — 주간 선택 승인 범위는 기존 주간 항목에 적용된다.
- 없음 — 두 저장소가 공유하는 발행·설치 권한과 기존 ADR 교체는 dotfiles-1p5so 스펙에 기록한다.
