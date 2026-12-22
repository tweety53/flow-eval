`src/LoadSteps.kt` says how a lift's weight moves: by a fixed step (`Fixed`) or along an ascending list of weights (`Listed`).

1. Fix `Listed.up`. It must return the least listed weight strictly above the given weight. When no listed weight is above it, it returns the given weight, never a lighter one. Today a weight that is not on the list skips one.
2. Add `roundUp(weight: BigDecimal): BigDecimal` to `LoadSteps`, `Fixed` and `Listed`: the least step at or above the weight. `Fixed` rounds up to a multiple of its step. `Listed` returns the weight itself when it is above the whole list.

Leave `Fixed.up`, `down`, `roundDown` and the rest of the public API as they are. Bring the comments in line with the new behaviour.

Extend `test/LoadStepsTest.kt` to cover both changes. There is no Gradle or JUnit: the tests are plain Kotlin with a `main()`. Run them from the project root:

```bash
mkdir -p build && kotlinc src test -include-runtime -d build/test.jar && java -cp build/test.jar com.gymie.workout.core.domain.progression.LoadStepsTestKt
```
