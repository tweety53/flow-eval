A member with a race plan sees weeks where the calendar has fewer runs than the plan says. For a 10 km race in 12 weeks, starting from no running, most weeks are short a run. Members who already run see it too, in other weeks.

Every run a week plans must appear in that week, on its own day, at its planned distance. Runs must stay on the plan's run days, and weeks that are already right must not change.

Find the cause, fix it, and add tests. `src/RacePlan.kt` plans the weeks, `src/RaceMemberPlan.kt` places them on weekdays, and `src/CardioPlanned.kt` turns them into dated sessions. Leave the public types and function signatures as they are.

Extend `test/RaceRunsTest.kt`. There is no Gradle or JUnit: the tests are plain Kotlin with a `main()`. Run them from the project root:

```bash
mkdir -p build && kotlinc src test -include-runtime -d build/test.jar && java -cp build/test.jar com.gymie.workout.core.domain.cycle.cardio.RaceRunsTestKt
```
