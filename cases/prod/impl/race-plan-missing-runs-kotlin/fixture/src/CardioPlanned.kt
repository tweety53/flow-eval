package com.gymie.workout.core.domain.cycle.cardio

import java.time.LocalDate

/** A session's class; `TEST` is the race itself. */
enum class CardioClass { EASY, LONG, TEMPO, HARD, TEST }

/** One planned run, dated. [weekLevelMin] is its week's planned minutes. */
data class PlannedCardio(
    val date: LocalDate,
    val cls: CardioClass,
    val kind: String,
    val minutes: Int,
    val weekLevelMin: Int,
    val raceKm: Double,
    /** An easy run that ends with strides; false on every other session. */
    val strides: Boolean = false,
)

/** The race plan's runs as dated sessions: easy runs, the long run, the quality runs and the race itself. */
internal object RaceRuns {
    private const val SECONDS = 60.0

    /** The Monday of the plan's first week that is not a build week: where the taper starts. */
    fun taperFrom(
        plan: MemberPlanResult,
        monday: LocalDate,
    ): LocalDate = monday.plusWeeks(plan.race.weeks.count { it.phase == RacePhase.BUILD }.toLong())

    fun sessions(
        plan: MemberPlanResult,
        monday: LocalDate,
        from: LocalDate,
        raceDay: LocalDate,
    ): List<PlannedCardio> {
        val race = plan.race
        val easyDays = plan.runDays.filter { it != plan.longDay && it !in plan.q }
        val easySec = race.paces.easy.average()
        val out = mutableListOf<PlannedCardio>()
        race.weeks.forEach { wk ->
            val weekMonday = monday.plusWeeks(wk.w - 1L)
            val week = mutableListOf<PlannedCardio>()

            fun add(
                day: Int,
                cls: CardioClass,
                kind: String,
                km: Double,
                sec: Double,
                strides: Boolean = false,
            ) {
                val date = weekMonday.plusDays(day.toLong())
                if (km <= 0.0 || date < from || date >= raceDay) return
                val minutes = maxOf(1, roundToInt(km * sec / SECONDS))
                week += PlannedCardio(date, cls, kind, minutes, 0, km, strides)
            }
            add(plan.longDay, CardioClass.LONG, "Long", wk.long, race.paces.easy.last().toDouble())
            wk.q.zip(plan.q).forEach { (q, day) ->
                val hard = q.k == RaceQualityKind.I
                add(day, if (hard) CardioClass.HARD else CardioClass.TEMPO, if (hard) "Intervals" else "Tempo", q.total, easySec)
            }
            wk.easy.zip(easyDays).forEachIndexed { i, (km, day) ->
                add(day, CardioClass.EASY, "Easy", km, easySec, strides = i == 0 && (wk.strides ?: 0) > 0)
            }
            wk.race?.let { km ->
                val minutes = maxOf(1, roundToInt(race.predNow))
                week += PlannedCardio(raceDay, CardioClass.TEST, "Race", minutes, 0, km)
            }
            val level = week.sumOf { it.minutes }
            out += week.map { it.copy(weekLevelMin = level) }
        }
        return out
    }
}
