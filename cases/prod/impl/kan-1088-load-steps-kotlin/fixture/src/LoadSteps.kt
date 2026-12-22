package com.gymie.workout.core.domain.progression

import java.math.BigDecimal
import java.math.RoundingMode

/**
 * How a line's load moves (C23, `prog.js:14–17`): a fixed step, or a list of weights (Gymie's
 * dumbbell list for the workout's unit). Exact [BigDecimal] arithmetic; no weight goes below zero.
 */
sealed interface LoadSteps {
    fun up(weight: BigDecimal): BigDecimal

    fun down(weight: BigDecimal): BigDecimal

    fun roundDown(weight: BigDecimal): BigDecimal

    data class Fixed(
        val step: BigDecimal,
    ) : LoadSteps {
        override fun up(weight: BigDecimal): BigDecimal = weight + step

        override fun down(weight: BigDecimal): BigDecimal = (weight - step).max(BigDecimal.ZERO)

        override fun roundDown(weight: BigDecimal): BigDecimal =
            weight.divide(step, 0, RoundingMode.FLOOR).multiply(step).max(BigDecimal.ZERO)
    }

    /** [weights] ascending. Up from a weight off the list goes one past the first listed weight at or above it, as the reference does. */
    data class Listed(
        val weights: List<BigDecimal>,
    ) : LoadSteps {
        override fun up(weight: BigDecimal): BigDecimal {
            val at = weights.indexOfFirst { it >= weight }.let { if (it < 0) weights.lastIndex else it }
            return weights[minOf(weights.lastIndex, at + 1)]
        }

        override fun down(weight: BigDecimal): BigDecimal = weights.lastOrNull { it < weight } ?: weights.first()

        override fun roundDown(weight: BigDecimal): BigDecimal = weights.lastOrNull { it <= weight } ?: weights.first()
    }
}
