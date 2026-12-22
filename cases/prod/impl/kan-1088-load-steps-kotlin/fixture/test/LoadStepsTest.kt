package com.gymie.workout.core.domain.progression

import java.math.BigDecimal

private val kgDumbbells =
    LoadSteps.Listed(
        (
            listOf("1", "2", "2.5", "3", "4", "5", "6", "7", "7.5", "8", "9", "10") +
                (0..15).map { BigDecimal("12.5").add(BigDecimal("2.5").multiply(BigDecimal(it))).toPlainString() }
        ).map(::BigDecimal),
    )

fun main() {
    aFixedStepMovesOneStepUpAndDownAndNeverBelowZero()
    theDumbbellListStepsAlongItsWeightsAndEndsAtItsLast()
    roundDownLandsOnTheGridAtOrUnderTheWeight()
    println("all tests passed")
}

private fun aFixedStepMovesOneStepUpAndDownAndNeverBelowZero() {
    val steps = LoadSteps.Fixed(BigDecimal("2.5"))

    assertWeight("62.5", steps.up(BigDecimal("60")))
    assertWeight("57.5", steps.down(BigDecimal("60")))
    assertWeight("0", steps.down(BigDecimal("2.5")))
    assertWeight("0", steps.down(BigDecimal("0")))
}

private fun theDumbbellListStepsAlongItsWeightsAndEndsAtItsLast() {
    assertWeight("2.5", kgDumbbells.up(BigDecimal("2")))
    assertWeight("12.5", kgDumbbells.up(BigDecimal("10")))
    assertWeight("50", kgDumbbells.up(BigDecimal("50")))
    assertWeight("10", kgDumbbells.down(BigDecimal("12.5")))
    assertWeight("1", kgDumbbells.down(BigDecimal("1")))
}

private fun roundDownLandsOnTheGridAtOrUnderTheWeight() {
    assertWeight("50", LoadSteps.Fixed(BigDecimal("2.5")).roundDown(BigDecimal("51")))
    assertWeight("30", kgDumbbells.roundDown(BigDecimal("31")))
    assertWeight("30", kgDumbbells.roundDown(BigDecimal("30")))
    assertWeight("1", kgDumbbells.roundDown(BigDecimal("0.5")))
}

private fun assertWeight(
    expected: String,
    actual: BigDecimal,
) = check(BigDecimal(expected).compareTo(actual) == 0) { "expected $expected but was $actual" }
