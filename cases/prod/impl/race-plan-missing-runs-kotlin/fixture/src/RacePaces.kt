package com.gymie.workout.core.domain.cycle.cardio

// VDOT (Daniels & Gilbert): paces and race predictions.

/** Seconds per km: easy (fast end, slow end), marathon, threshold, interval. */
data class RacePaces(
    val easy: List<Int>,
    val marathon: Int,
    val threshold: Int,
    val interval: Int,
)

internal fun vo2(v: Double): Double = -4.6 + 0.182258 * v + 0.000104 * v * v

internal fun pctMax(t: Double): Double = 0.8 + 0.1894393 * StrictMath.exp(-0.012778 * t) + 0.2989558 * StrictMath.exp(-0.1932605 * t)

internal fun vdot(
    m: Double,
    tMin: Double,
): Double = vo2(m / tMin) / pctMax(tMin)

internal fun vAt(x: Double): Double {
    val a = 0.000104
    val b = 0.182258
    val c = -(4.6 + x)
    return (-b + Math.sqrt(b * b - 4 * a * c)) / (2 * a)
}

/** Minutes to run [m] metres at VDOT [v]: bisection, 60 steps. */
internal fun raceMin(
    v: Double,
    m: Double,
): Double {
    var lo = m / 450
    var hi = m / 40
    repeat(BISECT_STEPS) {
        val mid = (lo + hi) / 2
        if (vdot(m, mid) > v) lo = mid else hi = mid
    }
    return (lo + hi) / 2
}

internal fun secKm(v: Double): Int = roundToInt(60000 / v)

internal fun paces(v: Double): RacePaces =
    RacePaces(
        easy = listOf(secKm(vAt(0.74 * v)), secKm(vAt(0.62 * v))),
        marathon = roundToInt(raceMin(v, MARATHON_M) * 60 / 42.195),
        threshold = secKm(vAt(0.88 * v)),
        interval = secKm(vAt(0.975 * v)),
    )

private const val BISECT_STEPS = 60
private const val MARATHON_M = 42195.0
