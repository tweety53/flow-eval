package com.gymie.workout.core.domain.cycle.cardio

import java.time.LocalDate

private val monday = LocalDate.of(2026, 10, 12)

fun main() {
    stridesGoOnAWeeksFirstEasyRunInTheWeeksThatCarryThemOnly()
    theTaperStartsAtTheFirstWeekThatIsNotABuildWeek()
    println("all tests passed")
}

private fun stridesGoOnAWeeksFirstEasyRunInTheWeeksThatCarryThemOnly() {
    val plan = plan(21, 6, 10.0)
    val sessions = RaceRuns.sessions(plan, monday, monday, monday.plusWeeks(5).plusDays(6))
    var strideWeeks = 0

    plan.race.weeks.forEach { wk ->
        val start = monday.plusWeeks(wk.w - 1L)
        val easy = sessions.filter { it.date >= start && it.date < start.plusWeeks(1) && it.kind == "Easy" }
        val carries = (wk.strides ?: 0) > 0 && easy.isNotEmpty()
        if (carries) strideWeeks++
        val expected = if (carries) listOf(easy.first().date) else emptyList()
        assertEquals(expected, easy.filter { it.strides }.map { it.date }, "week ${wk.w}")
    }

    check(strideWeeks > 0) { "the plan carries strides in no week" }
    assertEquals(emptyList(), sessions.filter { it.strides && it.kind != "Easy" }, "strides on other runs")
}

private fun theTaperStartsAtTheFirstWeekThatIsNotABuildWeek() {
    val plan = plan(10, 11, 20.0)
    val build = plan.race.weeks.count { it.phase == RacePhase.BUILD }

    assertEquals(monday.plusWeeks(build.toLong()), RaceRuns.taperFrom(plan, monday), "the taper's Monday")
}

private fun plan(
    dist: Int,
    weeks: Int,
    km0: Double,
): MemberPlanResult =
    RaceMemberPlan.plan(
        MemberInput(MemberRace(dist, weeks, km0, RaceGoal.FINISH, runs = 3), runDays = listOf(0, 1, 3, 4, 5)),
    )

private fun <T> assertEquals(
    expected: T,
    actual: T,
    what: String,
) = check(expected == actual) { "$what: expected $expected but was $actual" }
