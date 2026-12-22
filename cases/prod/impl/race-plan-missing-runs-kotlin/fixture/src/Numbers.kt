package com.gymie.workout.core.domain.cycle.cardio

/** Rounds to a whole number, a half toward +∞. */
internal fun round(x: Double): Double = Math.round(x).toDouble()

internal fun roundToInt(x: Double): Int = round(x).toInt()

internal fun clamp(
    x: Int,
    a: Int,
    b: Int,
): Int = maxOf(a, minOf(b, x))
