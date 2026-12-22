package heldout

import com.gymie.workout.core.domain.cycle.cardio.CardioNow
import com.gymie.workout.core.domain.cycle.cardio.MemberInput
import com.gymie.workout.core.domain.cycle.cardio.MemberRace
import com.gymie.workout.core.domain.cycle.cardio.PlannedCardio
import com.gymie.workout.core.domain.cycle.cardio.RaceGoal
import com.gymie.workout.core.domain.cycle.cardio.RaceMemberPlan
import com.gymie.workout.core.domain.cycle.cardio.RaceRuns
import java.time.LocalDate
import kotlin.system.exitProcess

private val monday = LocalDate.of(2026, 10, 12)

/** A race plan and its weeks: `any day:` lists a week's runs by kind, every other week pins their days too. */
private class Scenario(
    val name: String,
    val input: MemberInput,
    val raceKm: Double,
    val weeks: List<String>,
)

private const val ANY_DAY = "any day: "

private val scenarios =
    listOf(
        Scenario(
            "10 km from nothing",
            MemberInput(MemberRace(10, 12, 0.0, RaceGoal.FINISH), CardioNow.NONE),
            raceKm = 10.0,
            listOf(
                "any day: Easy 3.0, Long 3.0",
                "any day: Easy 3.0, Long 3.0",
                "any day: Easy 4.0, Long 3.0",
                "SUN Long 3.0",
                "any day: Easy 4.0 with strides, Long 3.0",
                "any day: Easy 5.0 with strides, Long 3.0",
                "any day: Easy 5.5 with strides, Long 3.3",
                "any day: Easy 3.0 with strides, Long 3.3",
                "any day: Easy 3.0, Easy 3.0 with strides, Long 3.6",
                "TUE Tempo 5.0, SUN Long 3.9",
                "any day: Easy 3.5, Easy 3.5 with strides, Long 4.2",
                "any day: Easy 3.0, Easy 3.0",
            ),
        ),
        Scenario(
            "10 km from 14 km a week",
            MemberInput(MemberRace(10, 12, 14.0, RaceGoal.FINISH)),
            raceKm = 10.0,
            listOf(
                "any day: Easy 3.0, Easy 3.0, Easy 3.0, Long 6.0",
                "any day: Easy 3.5, Easy 3.5, Easy 3.5, Long 6.5",
                "any day: Easy 4.0, Easy 4.0, Easy 4.0, Long 7.0",
                "any day: Easy 3.0, Easy 3.0, Easy 3.0, Long 5.0",
                "MON Easy 4.0, TUE Intervals 5.5, SAT Easy 4.0, SUN Long 7.5",
                "MON Easy 4.5, TUE Tempo 6.0, SAT Easy 4.5, SUN Long 8.0",
                "MON Easy 5.0, TUE Intervals 6.0, SAT Easy 5.0, SUN Long 8.5",
                "MON Easy 4.0, TUE Tempo 6.0, SAT Easy 4.0, SUN Long 6.0",
                "MON Easy 5.0, TUE Intervals 6.0, SAT Easy 5.0, SUN Long 9.0",
                "MON Easy 4.5, TUE Tempo 6.5, SAT Easy 4.5, SUN Long 9.0",
                "MON Easy 5.0, TUE Intervals 6.0, SAT Easy 5.0, SUN Long 9.0",
                "any day: Easy 3.0, Easy 3.0",
            ),
        ),
        Scenario(
            "10 km from 14 km a week on picked days",
            MemberInput(MemberRace(10, 12, 14.0, RaceGoal.FINISH), runDays = listOf(1, 3, 5, 6)),
            raceKm = 10.0,
            listOf(
                "any day: Easy 3.0, Easy 3.0, Easy 3.0, Long 6.0",
                "any day: Easy 3.5, Easy 3.5, Easy 3.5, Long 6.5",
                "any day: Easy 4.0, Easy 4.0, Easy 4.0, Long 7.0",
                "any day: Easy 3.0, Easy 3.0, Easy 3.0, Long 5.0",
                "TUE Intervals 5.5, THU Easy 4.0, SAT Easy 4.0, SUN Long 7.5",
                "TUE Tempo 6.0, THU Easy 4.5, SAT Easy 4.5, SUN Long 8.0",
                "TUE Intervals 6.0, THU Easy 5.0, SAT Easy 5.0, SUN Long 8.5",
                "TUE Tempo 6.0, THU Easy 4.0, SAT Easy 4.0, SUN Long 6.0",
                "TUE Intervals 6.0, THU Easy 5.0, SAT Easy 5.0, SUN Long 9.0",
                "TUE Tempo 6.5, THU Easy 4.5, SAT Easy 4.5, SUN Long 9.0",
                "TUE Intervals 6.0, THU Easy 5.0, SAT Easy 5.0, SUN Long 9.0",
                "any day: Easy 3.0, Easy 3.0",
            ),
        ),
        Scenario(
            "10 km for time from 35 km a week",
            MemberInput(MemberRace(10, 12, 35.0, RaceGoal.TIME, runs = 5), CardioNow.REGULAR),
            raceKm = 10.0,
            listOf(
                "any day: Easy 7.5, Easy 7.5, Easy 7.5, Easy 7.5, Long 6.5",
                "any day: Easy 7.5, Easy 7.5, Easy 7.5, Easy 7.5, Long 7.0",
                "MON Easy 8.0, TUE Tempo 7.5, THU Intervals 7.0, SAT Easy 8.0, SUN Long 7.5",
                "any day: Easy 5.5, Easy 5.5, Easy 5.5, Long 6.0, Tempo 7.0",
                "MON Easy 7.5, TUE Tempo 7.5, THU Intervals 7.0, SAT Easy 7.5, SUN Long 8.0",
                "MON Easy 7.5, TUE Tempo 7.5, THU Intervals 7.0, SAT Easy 7.5, SUN Long 8.5",
                "MON Easy 7.0, TUE Tempo 7.5, THU Intervals 7.0, SAT Easy 7.0, SUN Long 9.0",
                "any day: Easy 5.0, Easy 5.0, Easy 5.0, Long 7.0, Tempo 7.0",
                "MON Easy 7.0, TUE Tempo 7.5, THU Intervals 7.0, SAT Easy 7.0, SUN Long 9.5",
                "MON Easy 6.5, TUE Tempo 7.5, THU Intervals 7.0, SAT Easy 6.5, SUN Long 10.0",
                "MON Easy 6.0, TUE Tempo 7.5, THU Intervals 7.0, SAT Easy 6.0, SUN Long 11.0",
                "any day: Easy 5.0, Easy 5.0, Easy 5.0",
            ),
        ),
        Scenario(
            "half marathon from 5 km a week",
            MemberInput(MemberRace(21, 14, 5.0, RaceGoal.FINISH)),
            raceKm = 21.097,
            listOf(
                "SAT Easy 3.0, SUN Long 3.0",
                "SAT Easy 3.0, SUN Long 3.0",
                "SAT Easy 3.5, SUN Long 3.5",
                "SUN Long 3.5",
                "SAT Easy 3.5, SUN Long 3.5",
                "SAT Easy 4.0, SUN Long 3.8",
                "SAT Easy 4.5, SUN Long 4.1",
                "SUN Long 4.1",
                "SAT Easy 5.5, SUN Long 4.5",
                "any day: Easy 3.0, Easy 3.0, Long 4.9",
                "any day: Easy 3.5, Easy 3.5, Long 5.3",
                "any day: Easy 4.0, Easy 4.0, Long 5.8",
                "any day: Easy 3.5, Easy 3.5, Long 4.0",
                "any day: Easy 3.0, Easy 3.0",
            ),
        ),
        Scenario(
            "5 km from nothing",
            MemberInput(MemberRace(5, 14, 0.0, RaceGoal.FINISH, runs = 3), CardioNow.NONE),
            raceKm = 5.0,
            listOf(
                "any day: Easy 3.0, Long 3.0",
                "any day: Easy 3.0, Long 3.0",
                "any day: Easy 4.0, Long 3.0",
                "SUN Long 3.0",
                "any day: Easy 4.0 with strides, Long 3.0",
                "any day: Easy 5.0 with strides, Long 3.0",
                "any day: Easy 5.5 with strides, Long 3.3",
                "any day: Easy 3.0 with strides, Long 3.3",
                "any day: Easy 3.0, Easy 3.0 with strides, Long 3.6",
                "TUE Tempo 5.0, SUN Long 3.9",
                "any day: Easy 3.5, Easy 3.5 with strides, Long 4.2",
                "TUE Tempo 5.0, SUN Long 4.6",
                "any day: Easy 3.0, Intervals 5.0, Long 5.0",
                "any day: Easy 3.0",
            ),
        ),
    )

private var failures = 0

/** Prints every failed check and exits 1 when there is one. */
fun main() {
    scenarios.forEach(::verify)
    if (failures > 0) {
        println("$failures checks failed")
        exitProcess(1)
    }
    println("all checks passed")
}

private fun verify(s: Scenario) {
    val plan = RaceMemberPlan.plan(s.input)
    val raceDay = monday.plusWeeks(s.weeks.size - 1L).plusDays(6)
    val sessions = RaceRuns.sessions(plan, monday, monday, raceDay)

    s.weeks.forEachIndexed { i, want ->
        val start = monday.plusWeeks(i.toLong())
        val week = sessions.filter { it.date >= start && it.date < start.plusWeeks(1) && it.kind != "Race" }
        val got = if (want.startsWith(ANY_DAY)) byKind(week) else byDay(week)
        expect("${s.name}, week ${i + 1}", want, got)
    }
    expect("${s.name}, race", listOf(raceDay to s.raceKm), sessions.filter { it.kind == "Race" }.map { it.date to it.raceKm })
    expect("${s.name}, days with two runs", emptySet<LocalDate>(), sessions.groupBy { it.date }.filter { it.value.size > 1 }.keys)

    expect("${s.name}, too many run days", true, plan.runDays.size <= (s.input.race.runs ?: 4))
    val runDays = s.input.runDays ?: plan.runDays
    val stray = sessions.filter { it.kind != "Race" && it.date.dayOfWeek.value - 1 !in runDays }
    expect("${s.name}, runs off the run days", emptyList<LocalDate>(), stray.map { it.date })
}

private fun byKind(week: List<PlannedCardio>): String = ANY_DAY + week.map(::run).sorted().joinToString()

private fun byDay(week: List<PlannedCardio>): String =
    week.sortedBy { it.date }.joinToString { "${it.date.dayOfWeek.name.take(3)} ${run(it)}" }

private fun run(p: PlannedCardio): String = "${p.kind} ${p.raceKm}" + if (p.strides) " with strides" else ""

private fun expect(
    name: String,
    want: Any,
    got: Any,
) {
    if (want == got) return
    failures++
    println("$name: got $got, want $want")
}
