package com.gymie.workout.core.domain.cycle.cardio

import kotlin.math.ceil
import kotlin.math.floor

enum class RaceGoal { FINISH, TIME }

/** What the member does now. */
enum class CardioNow { NONE, SOME, REGULAR, LOTS }

/** Mostly easy, two quality runs, run-walk. */
enum class RaceStrategy(
    val quality: Int,
) {
    EASY(1),
    THRESHOLD(2),
    RUNWALK(0),
}

enum class RacePhase { BUILD, TAPER, RACE }

/** Intervals, threshold (tempo), marathon pace. */
enum class RaceQualityKind { I, T, M }

/** What a build starts from. [dist] is 5, 10, 21 or 42; distances in km. */
data class RaceInput(
    val dist: Int = 10,
    val weeks: Int = 12,
    val km0: Double = 15.0,
    val long0: Double = 6.0,
    val runs: Int = 4,
    val goal: RaceGoal = RaceGoal.FINISH,
    val now: CardioNow = CardioNow.SOME,
    val vdot: Double? = null,
)

data class RaceQuality(
    val k: RaceQualityKind,
    val km: Double,
    val total: Double,
)

/** One week; [race] is set on the race week only, [plannedK] and [strides] on every other. */
data class RaceWeek(
    val w: Int,
    val phase: RacePhase,
    val km: Double,
    val plannedK: Int?,
    val long: Double,
    val q: List<RaceQuality>,
    val easy: List<Double>,
    val runs: Int,
    val cut: Boolean,
    val strides: Int?,
    val race: Double? = null,
    val ratio: String? = null,
    val mpFinish: Int? = null,
)

data class RacePlanResult(
    val input: RaceInput,
    val strategy: RaceStrategy,
    val peak: Double,
    val weeks: List<RaceWeek>,
    val feasible: Boolean,
    val vdot: Double,
    val paces: RacePaces,
    val predNow: Double,
    val peakK: Int,
    val peakL: Double,
)

object RacePlan {
    /** The weeks of a build to race day. */
    fun plan(m: RaceInput): RacePlanResult {
        val s = suggest(m)
        val req = req(m.dist)
        val need = longNeed(m, s)
        val share = shareFor(m, s)
        var p = maxOf(peakFor(m, s), ceil(need / share).toInt()).toDouble()
        val v = m.vdot ?: VDOT0.getValue(m.now)
        val pc = paces(v)
        if (p < m.km0) p = minOf(m.km0, req.peakHi * 1.1) // never plan below what the member already runs
        val build = buildWeeks(m, s, req, need, share, p)
        val weeks = build.weeks.toMutableList()
        val t = req.taper.size
        val b = m.weeks - t
        req.taper.forEachIndexed { i, f ->
            val last = i == t - 1
            val k2 = roundToInt(build.peakK * f)
            val l2 = if (last) 0.0 else round(build.peakL * (if (i == 0 && t > 1) 0.7 else 0.5))
            weeks += week(m, s, b + i + 1, if (last) RacePhase.RACE else RacePhase.TAPER, k2, l2, false, build.lcap)
        }
        val feasible =
            build.peakL >= need - 0.5 && build.peakK >= roundToInt(maxOf(peakFor(m, s).toDouble(), need / share) * 0.85)
        return RacePlanResult(
            input = m,
            strategy = s,
            peak = p,
            weeks = weeks,
            feasible = feasible,
            vdot = v,
            paces = pc,
            predNow = raceMin(v, distMetres(m.dist)),
            peakK = build.peakK,
            peakL = build.peakL,
        )
    }
}

/** The strategy Gymie suggests. */
internal fun suggest(m: RaceInput): RaceStrategy =
    when {
        m.km0 < 8 && m.dist >= 21 -> RaceStrategy.RUNWALK
        m.dist == 42 && m.km0 < 20 && m.goal != RaceGoal.TIME -> RaceStrategy.RUNWALK
        m.runs >= 5 && m.km0 >= 30 && m.goal == RaceGoal.TIME -> RaceStrategy.THRESHOLD
        fits(RaceStrategy.EASY, m) -> RaceStrategy.EASY
        else -> RaceStrategy.RUNWALK
    }

internal fun fits(
    s: RaceStrategy,
    m: RaceInput,
): Boolean =
    when (s) {
        RaceStrategy.THRESHOLD -> m.runs >= 4 && m.km0 >= 20
        RaceStrategy.EASY -> m.km0 >= 8 || m.dist <= 10
        RaceStrategy.RUNWALK -> true
    }

private fun peakFor(
    m: RaceInput,
    s: RaceStrategy,
): Int {
    val r = req(m.dist)
    val t = ((m.runs - 3) / 3.0).coerceIn(0.0, 1.0)
    var p = r.peakLo + (r.peakHi - r.peakLo) * t
    if (m.goal == RaceGoal.FINISH) p = maxOf(r.peakLo.toDouble(), p * 0.9)
    if (s == RaceStrategy.RUNWALK) p *= 0.85
    return roundToInt(p)
}

private fun longNeed(
    m: RaceInput,
    s: RaceStrategy,
): Int {
    val r = req(m.dist)
    return when {
        s == RaceStrategy.RUNWALK -> minOf(r.longF + (if (m.dist == 42) 2 else 1), r.longCap)
        m.goal == RaceGoal.TIME -> r.longT
        else -> r.longF
    }
}

private fun shareFor(
    m: RaceInput,
    s: RaceStrategy,
): Double {
    val a = SHARE.getValue(m.dist)[clamp(m.runs, 3, 6) - 3]
    return when (s) {
        RaceStrategy.RUNWALK -> a + 0.12
        else -> a
    }
}

private class Build(
    val weeks: List<RaceWeek>,
    val peakK: Int,
    val peakL: Double,
    val lcap: Double,
)

/** The build weeks: the ramp, the step-back weeks and the long-run limit. */
private fun buildWeeks(
    m: RaceInput,
    s: RaceStrategy,
    req: Req,
    need: Int,
    share: Double,
    p: Double,
): Build {
    val b = m.weeks - req.taper.size
    val weeks = mutableListOf<RaceWeek>()
    val lh4 = mutableListOf(maxOf(m.long0, 3.0))
    var kb = if (m.km0 < 4) 6.0 else m.km0
    var lb = maxOf(m.long0, minOf(3.0, kb))
    val planned = mutableListOf<Double>()
    var peakL = 0.0
    var peakK = 0
    var lcap = 0.0
    for (w in 1..b) {
        val cut = w % CUT_EVERY == 0 && w < b - 1
        val k: Int
        if (cut) {
            k = roundToInt(kb * 0.8)
        } else if (w == 1 && m.km0 < 4) {
            k = 6
        } else {
            val pb = planned.filterIndexed { i, _ -> !weeks[i].cut }
            val two = if (pb.size >= 2) pb[pb.size - 2] else m.km0
            val up = minOf(maxOf(kb * 1.10, kb + 2), kb * 1.20, maxOf(two, m.km0, 5.0) * 1.30)
            var kk = roundToInt(maxOf(minOf(p, up), minOf(kb, p)))
            if (kk > up) kk = floor(up).toInt()
            k = kk
            kb = k.toDouble()
        }
        val lmax = minOf(req.longCap.toDouble(), share * k)
        val step = maxOf(0.5, floor(lb * 0.10 * 2) / 2)
        var lw: Double
        if (cut) {
            lw = round(lb * 0.75)
        } else {
            lw = floor(minOf(lmax, maxOf(minOf(lb, lmax), minOf(lb + step, maxOf(need.toDouble(), lb)))) * 2) / 2
            if (m.dist == 42 && w > b - 3) lw = minOf(lw, lb)
            lb = maxOf(lb, lw)
        }
        lw = maxOf(minOf(lw, k.toDouble()), minOf(3.0, k.toDouble()))
        val m4 = lh4.takeLast(4).max()
        lcap = if (m4 < 5) floor(m4 * 1.1 * 10 + 1e-9) / 10 else maxOf(m4 + 0.5, floor(m4 * 1.1 * 2) / 2)
        lw = minOf(lw, lcap)
        var x = week(m, s, w, RacePhase.BUILD, k, lw, cut, lcap)
        val lc = if (cut) minOf(lcap, lh4.last()) else lcap
        if (x.long > lc + 1e-9) x = x.copy(km = round((x.km - (x.long - lc)) * 2) / 2, long = lc)
        weeks += x
        lh4 += x.long
        planned += minOf(k.toDouble(), x.km)
        peakL = maxOf(peakL, lw)
        peakK = maxOf(peakK, k)
    }
    return Build(weeks, peakK, peakL, lcap)
}

/** One week: runs, long, quality — never more quality than the strategy and the phase allow. */
private fun week(
    m: RaceInput,
    s: RaceStrategy,
    w: Int,
    phase: RacePhase,
    k: Int,
    lw0: Double,
    cut: Boolean,
    lcap: Double,
): RaceWeek {
    if (phase == RacePhase.RACE) return raceWeek(m, w, k, m.runs)
    val q = mutableListOf<RaceQuality>()
    var strides = quality(m, s, w, k, qualityCount(m, s, w, phase, cut), q)
    while (q.isNotEmpty() && lw0 + q.sumOf { it.total } > k + 0.25) {
        q.removeAt(q.size - 1)
        strides = true
    }
    val qkm = q.sumOf { it.total }
    var ne = m.runs - 1 - q.size
    var lw = lw0
    val left = maxOf(0.0, k - lw - qkm)
    while (ne > 0 && left / ne < 3) ne--
    val easy = List(ne) { floor(left / ne * 2) / 2 }
    if (ne == 0 && left >= 1.5) lw = minOf(lw + left, maxOf(lw, k.toDouble()), lcap)
    return RaceWeek(
        w = w,
        phase = phase,
        km = round((lw + qkm + easy.sum()) * 2) / 2,
        plannedK = k,
        long = lw,
        q = q,
        easy = easy,
        runs = 1 + q.size + easy.size,
        cut = cut,
        strides = if (strides && easy.isNotEmpty()) 1 else 0,
        ratio = if (s == RaceStrategy.RUNWALK) runWalkRatio(lw) else null,
        mpFinish = if (phase == RacePhase.BUILD && !cut) marathonPaceFinish(m, s, w, lw) else null,
    )
}

/** Quality sessions a week — none early, one on a step-back week, one in the taper. */
private fun qualityCount(
    m: RaceInput,
    s: RaceStrategy,
    w: Int,
    phase: RacePhase,
    cut: Boolean,
): Int {
    val firstWeeks = if (m.km0 < 15) 4 else 2
    var nq = minOf(s.quality, maxOf(0, m.runs - 1))
    if (s == RaceStrategy.THRESHOLD && m.runs < 4) nq = 1
    if (w <= firstWeeks) return 0
    if (cut) nq = minOf(nq, 1)
    if (phase == RacePhase.TAPER) nq = minOf(nq, 1)
    return nq
}

/** Fills [q] with [nq] quality sessions, each never over its share; true when one became strides. */
private fun quality(
    m: RaceInput,
    s: RaceStrategy,
    w: Int,
    k: Int,
    nq: Int,
    q: MutableList<RaceQuality>,
): Boolean {
    var strides = false
    for (i in 0 until nq) {
        val kind = qualityKind(m, s, w, i)
        val cap =
            when (kind) {
                RaceQualityKind.I -> minOf(0.08 * k, 10.0)
                RaceQualityKind.T -> minOf(0.10 * k, 13.0)
                RaceQualityKind.M -> minOf(0.20 * k, 16.0)
            }
        val km = floor(cap * 2) / 2
        if (km < 1) {
            strides = true
            continue
        }
        q += RaceQuality(kind, km, round((km + 4) * 2) / 2)
    }
    return strides
}

/** The race week: the race and the easy runs around it. */
private fun raceWeek(
    m: RaceInput,
    w: Int,
    k: Int,
    runs: Int,
): RaceWeek {
    val raceKm = distMetres(m.dist) / 1000
    val ne = maxOf(1, runs - 2)
    val e0 = maxOf(3, roundToInt((k - raceKm) / ne))
    return RaceWeek(
        w = w,
        phase = RacePhase.RACE,
        km = round(raceKm + e0 * ne),
        plannedK = null,
        long = 0.0,
        q = emptyList(),
        easy = List(ne) { minOf(e0, 8).toDouble() },
        runs = ne + 1,
        cut = false,
        strides = null,
        race = raceKm,
    )
}

/** The marathon-pace finish of a long build run. */
private fun marathonPaceFinish(
    m: RaceInput,
    s: RaceStrategy,
    w: Int,
    lw: Double,
): Int? = if (s != RaceStrategy.RUNWALK && m.dist == 42 && w > 6 && lw >= 18) roundToInt(lw * 0.25) else null

private fun qualityKind(
    m: RaceInput,
    s: RaceStrategy,
    w: Int,
    i: Int,
): RaceQualityKind =
    when {
        s == RaceStrategy.THRESHOLD -> {
            if (i == 0) {
                RaceQualityKind.T
            } else if (m.dist >= 21) {
                RaceQualityKind.M
            } else {
                RaceQualityKind.I
            }
        }

        w % 2 == 1 -> {
            RaceQualityKind.I
        }

        else -> {
            RaceQualityKind.T
        }
    }

private fun runWalkRatio(lw: Double): String =
    when {
        lw < 10 -> "2:1"
        lw < 16 -> "4:1"
        lw < 24 -> "6:1"
        else -> "8:1"
    }

/** What each distance asks at its peak. */
private class Req(
    val peakLo: Int,
    val peakHi: Int,
    val longF: Int,
    val longT: Int,
    val longCap: Int,
    val taper: List<Double>,
)

private fun req(dist: Int): Req = REQ[dist] ?: throw IllegalArgumentException("race distance $dist is not 5, 10, 21 or 42")

private fun distMetres(dist: Int): Double = DIST_M.getValue(dist)

private const val CUT_EVERY = 4

internal val VDOT0 = mapOf(CardioNow.NONE to 28.0, CardioNow.SOME to 33.0, CardioNow.REGULAR to 38.0, CardioNow.LOTS to 43.0)
private val DIST_M = mapOf(5 to 5000.0, 10 to 10000.0, 21 to 21097.0, 42 to 42195.0)
private val REQ =
    mapOf(
        5 to Req(15, 30, 5, 8, 12, listOf(0.65)),
        10 to Req(22, 40, 9, 13, 16, listOf(0.65)),
        21 to Req(32, 55, 16, 19, 22, listOf(0.75, 0.55)),
        42 to Req(50, 75, 26, 30, 32, listOf(0.80, 0.60, 0.40)),
    )
private val SHARE =
    mapOf(
        5 to listOf(0.40, 0.35, 0.30, 0.30),
        10 to listOf(0.45, 0.40, 0.35, 0.30),
        21 to listOf(0.50, 0.45, 0.40, 0.35),
        42 to listOf(0.55, 0.50, 0.45, 0.40),
    )
